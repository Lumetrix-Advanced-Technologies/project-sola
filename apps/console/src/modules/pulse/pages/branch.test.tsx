import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { fakeApi, me, renderAt, type Handler } from '../../connect/test/harness'
import { CTG, MAIN } from '../../stock/test/branches'
import { Component as Orders } from './Orders'
import { Component as Overview } from './Overview'

const OWNER = { roles: ['owner'], permissions: ['*'] }

const row = (over: Record<string, unknown>) => ({
  order_id: 'o1',
  number: 'SO-2026-000301',
  status: 'delivered',
  channel: 'manual',
  branch_id: 'b-main',
  total_minor: 120_000,
  net_profit_minor: 59_800,
  ad_cost_allocated_minor: 0,
  campaign_id: null,
  created_at: '2026-12-10T05:00:00Z',
  ...over,
})

const tiles = { carts: 0, orders: 1, delivered: 1, refused: 0, cancelled: 0, gmv_minor: 120_000, ad_spend_minor: 0, conversations: 0, conversion_bp: 0, delivery_rate_bp: 10_000, rto_rate_bp: 0, aov_minor: 120_000, cpa_minor: 0 }
const overview = (branch?: string) => ({
  range: { from: '2026-11-13', to: '2026-12-12', days: 30, timezone: 'Asia/Dhaka' },
  previous_range: { from: '2026-10-14', to: '2026-11-12', days: 30, timezone: 'Asia/Dhaka' },
  currency: 'BDT',
  ...(branch ? { branch_id: branch } : {}),
  profit_enabled: false,
  totals: tiles,
  previous_totals: { ...tiles, orders: 0, delivered: 0, gmv_minor: 0 },
  series: [],
  freshness: { kpis_computed_at: null, ads_synced_at: null, ads_synced_through: null, ad_accounts: 0, ad_account_errors: 0 },
})

function api(extra: Handler[] = []) {
  return fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack: 'BD' }) } : undefined),
    ({ path }) => (path === '/v1/stock/branches' ? { body: { data: [MAIN, CTG] } } : undefined),
    ({ path }) => (path === '/v1/pulse/channels' ? { body: { data: [], currency: 'BDT' } } : undefined),
    ({ path }) => (path === '/v1/pulse/campaigns' ? { body: { data: [], organic: null, unmatched_orders: 0, currency: 'BDT' } } : undefined),
    ({ path }) => (path === '/v1/pulse/alerts' || path === '/v1/pulse/ad-accounts' ? { body: { data: [] } } : undefined),
    ...extra,
  ])
}

// Public beta, track B1: the profit screens narrow to one branch
describe('Profit by branch', () => {
  // the daily chart measures itself with a ResizeObserver jsdom does not have
  const RO = globalThis.ResizeObserver
  beforeAll(() => {
    globalThis.ResizeObserver = class {
      observe() {}
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver
  })
  afterAll(() => {
    globalThis.ResizeObserver = RO
  })

  it('order economics filter by branch and show each order’s branch', async () => {
    const user = userEvent.setup()
    const { client, calls } = api([
      ({ path }) => (path === '/v1/pulse/orders' ? { body: { data: [row({}), row({ order_id: 'o2', number: 'SO-2026-000302', branch_id: 'b-ctg' })], next_cursor: null } } : undefined),
    ])
    renderAt(<Orders />, { path: '/pulse/orders', client, roles: OWNER.roles })
    expect(await screen.findByRole('columnheader', { name: 'Branch' })).toBeInTheDocument()
    const rows = await screen.findAllByRole('row')
    expect(rows.some((r) => within(r).queryByText('Chattogram Agrabad'))).toBe(true)
    await user.selectOptions(screen.getByLabelText('Branch'), 'b-ctg')
    await waitFor(() => expect(calls.some((c) => c.path.startsWith('/v1/pulse/orders?') && c.path.includes('branch_id=b-ctg'))).toBe(true))
  })

  it('the profit overview of one branch asks the server for that branch', async () => {
    const user = userEvent.setup()
    const { client, calls } = api([
      ({ path, url }) => (path === '/v1/pulse/overview' ? { body: overview(url.searchParams.get('branch_id') ?? undefined) } : undefined),
    ])
    renderAt(<Overview />, { path: '/pulse?branch=b-ctg', client, roles: OWNER.roles })
    await waitFor(() => expect(calls.some((c) => c.path.startsWith('/v1/pulse/overview?') && c.path.includes('branch_id=b-ctg'))).toBe(true))
    const filter = await screen.findByLabelText('Branch')
    expect(filter).toHaveValue('b-ctg')
    expect(await screen.findByText(/One branch’s orders/)).toBeInTheDocument()
    await user.selectOptions(filter, '')
    await waitFor(() => expect(calls.some((c) => c.path.startsWith('/v1/pulse/overview?') && !c.path.includes('branch_id'))).toBe(true))
    expect(screen.getByText(/Ad spend matched to delivered, paid orders/)).toBeInTheDocument()
  })
})
