import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { RevenueReport, RevenueRow } from '@owletly/sdk/modules/ops'
import { fakeCore, opsAction, opsMe, renderOps, stubDialogs, type Handler } from '../test/alphaHarness'
import { zeroFigures } from '../lib/revenue'
import { RevenuePage } from './RevenuePage'

beforeEach(() => {
  stubDialogs()
  // jsdom has no ResizeObserver; the monthly chart measures its width with one
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  )
})
afterEach(() => vi.unstubAllGlobals())

const READ = ['ops.billing.read', 'ops.action.run', 'ops.settings.read']

// ADR-0028: one holder (Lumetrix); BDT is the Bangladesh rail's (bKash + Nagad), AUD the Stripe rail's
const row = (over: Partial<RevenueRow>): RevenueRow => ({
  ...zeroFigures(),
  holder: 'lumetrix',
  holder_entity: 'Lumetrix',
  holder_country: 'AU',
  currency: 'BDT',
  ...over,
})

const report: RevenueReport = {
  from: '2026-01-01T00:00:00Z',
  to: '2026-12-01T00:00:00Z',
  reporting_currency: 'AUD',
  generated_at: '2026-12-22T00:00:00Z',
  by_holder: [row({ collected_minor: 499000, invoices: 1, paid_invoices: 1 })],
  by_currency: [row({ holder: '', collected_minor: 499000, invoices: 1, paid_invoices: 1 })],
  by_account: [row({ account: 'bkash', account_label: 'bKash merchant account', collected_minor: 499000, invoices: 1, paid_invoices: 1 })],
  rows: [row({ account: 'bkash', plan: 'growth', month: '2026-09', collected_minor: 499000, invoices: 1, paid_invoices: 1 })],
  tax_by_regime: [],
  mrr: [],
  total: { ...zeroFigures(), currency: 'AUD', label: 'AUD total', complete: true, missing_currencies: [], mrr_minor: 0, mrr_net_minor: 0, arr_minor: 0, arr_net_minor: 0, rates: [] },
  notes: [],
}

/** GET /ops/v1/billing/revenue, whatever the query (the test reads the query it was sent). */
const revenue: Handler = ({ path, method }) => (method === 'GET' && path === '/ops/v1/billing/revenue' ? { body: report } : undefined)

const revenueCalls = (calls: ReturnType<typeof fakeCore>['calls']) => calls.filter((c) => c.method === 'GET' && c.path === '/ops/v1/billing/revenue')

function core() {
  return fakeCore([
    opsMe(READ),
    revenue,
    opsAction('billing.list_fx_rates', { data: [] }),
    opsAction('billing.list_fx_proposals', { data: [] }),
    opsAction('billing.list_revenue_months', { data: [] }),
  ])
}

describe('ops → Revenue (one holder, ADR-0028)', () => {
  it('offers "All accounts" or one settlement account as the scope and never sends a holder filter', async () => {
    const c = core()
    renderOps(<RevenuePage />, { core: c, path: '/revenue' })
    expect(await screen.findByRole('heading', { name: 'Lumetrix' })).toBeInTheDocument()
    const scope = screen.getByLabelText('Scope') as HTMLSelectElement
    expect([...scope.options].map((o) => [o.value, o.text])).toEqual([
      ['', 'All accounts'],
      ['account:bkash', 'bKash · Lumetrix'],
      ['account:nagad', 'Nagad · Lumetrix'],
      ['account:stripe', 'Stripe · Lumetrix'],
    ])
    const [first] = revenueCalls(c.calls)
    expect(first).toBeDefined()
    expect(first!.query.has('holder')).toBe(false)
    expect(first!.query.has('account')).toBe(false)
    expect(first!.query.get('reporting_currency')).toBe('AUD')
    // the BDT group lists the rail's two accounts although only bKash has a row (Nagad exists before its first payment)
    const table = screen.getByRole('table', { name: 'Settlement accounts, in BDT' })
    expect(within(table).getAllByRole('columnheader').slice(1).map((h) => h.textContent)).toEqual(['bKash · Lumetrix1 invoice', 'Nagad · Lumetrixno invoices yet'])
  })

  it('narrows the server report to one settlement account with ?account, still without a holder', async () => {
    const user = userEvent.setup()
    const c = core()
    renderOps(<RevenuePage />, { core: c, path: '/revenue' })
    await screen.findByRole('heading', { name: 'Lumetrix' })
    await user.selectOptions(screen.getByLabelText('Scope'), 'account:nagad')
    await waitFor(() => expect(revenueCalls(c.calls).some((r) => r.query.get('account') === 'nagad')).toBe(true))
    expect(revenueCalls(c.calls).every((r) => !r.query.has('holder'))).toBe(true)
    // the scoped column is the only one left in the BDT table
    const table = await screen.findByRole('table', { name: 'Settlement accounts, in BDT' })
    await waitFor(() => expect(within(table).getAllByRole('columnheader')).toHaveLength(2))
    expect(within(table).getAllByRole('columnheader')[1]!.textContent).toContain('Nagad · Lumetrix')
  })

  it('reads an unknown ?scope as "All accounts" (the URL is shared with the founders and may be stale)', async () => {
    const c = core()
    renderOps(<RevenuePage />, { core: c, path: '/revenue?scope=holder:lumetrix' })
    await screen.findByRole('heading', { name: 'Lumetrix' })
    expect((screen.getByLabelText('Scope') as HTMLSelectElement).value).toBe('')
    expect(revenueCalls(c.calls)[0]!.query.has('holder')).toBe(false)
    expect(revenueCalls(c.calls)[0]!.query.has('account')).toBe(false)
  })
})
