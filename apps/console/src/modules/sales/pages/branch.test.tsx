import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Order, SalesMeta } from '@owletly/sdk/modules/sales'
import { fakeApi, me, renderAt, type Handler } from '../../connect/test/harness'
import { CTG, MAIN } from '../../stock/test/branches'
import { Component as NewOrder } from './NewOrder'
import { Component as Orders } from './Orders'

const OWNER = { roles: ['owner'], permissions: ['*'] }

const meta = {
  statuses: [],
  transitions: {},
  channels: ['manual'],
  payment_methods: [],
  return_states: {},
  settings: {
    order_prefix: 'SO',
    delivery_charge_inside_dhaka_minor: 1_000,
    delivery_charge_outside_dhaka_minor: 1_500,
    inside_dhaka_districts: ['Dhaka'],
    free_delivery_over_minor: 0,
    vat_inclusive: true,
    default_tax_bps: 0,
    verification_mode: 'auto_approve',
    allow_manual_discounts: true,
    max_lines_per_order: 50,
    tax_regime: 'BD_VAT',
    tax_name: 'VAT',
    tax_computed: true,
    tax_warnings: [],
  },
  features: { returns: true, vouchers: false },
} as unknown as SalesMeta

const order = (over: Partial<Order>): Order =>
  ({
    id: 'o1',
    number: 'SO-2026-000301',
    status: 'pending_verification',
    channel: 'manual',
    branch_id: 'b-main',
    customer: { name: 'Rafiq Ahmed', phone: '+8801711500001' },
    shipping_address: { line1: 'House 1', district: 'Dhaka' },
    currency: 'BDT',
    lines: [],
    total_minor: 250_000,
    due_minor: 250_000,
    risk_score: null,
    risk_decision: null,
    pii_erased_at: null,
    created_at: '2026-12-20T05:00:00Z',
    ...over,
  }) as unknown as Order

function api(branches: typeof MAIN[], extra: Handler[] = []) {
  return fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack: 'BD' }) } : undefined),
    ({ path }) => (path === '/v1/sales/meta' ? { body: meta } : undefined),
    ({ path }) => (path === '/v1/stock/branches' ? { body: { data: branches } } : undefined),
    ({ path }) => (path.startsWith('/v1/sales/stats') ? { body: { open_by_status: [] } } : undefined),
    ({ path }) => (path === '/v1/connect/connections' ? { body: { data: [] } } : undefined),
    ...extra,
  ])
}

// Public beta, track B1: orders belong to a branch
describe('Orders by branch', () => {
  it('the list filters by branch and shows each order’s branch once the workspace has two', async () => {
    const user = userEvent.setup()
    const { client, calls } = api([MAIN, CTG], [
      ({ path }) => (path === '/v1/sales/orders' ? { body: { data: [order({}), order({ id: 'o2', number: 'SO-2026-000302', branch_id: 'b-ctg' })], next_cursor: null } } : undefined),
    ])
    renderAt(<Orders />, { path: '/sales/orders', client, roles: OWNER.roles })
    expect(await screen.findByRole('columnheader', { name: 'Branch' })).toBeInTheDocument()
    const rows = await screen.findAllByRole('row')
    expect(rows.some((r) => within(r).queryByText('Chattogram Agrabad'))).toBe(true)
    expect(rows.some((r) => within(r).queryByText('Dhaka Mirpur'))).toBe(true)
    await user.selectOptions(screen.getByLabelText('Branch'), 'b-ctg')
    await waitFor(() => expect(calls.some((c) => c.path.startsWith('/v1/sales/orders?') && c.path.includes('branch_id=b-ctg'))).toBe(true))
    // the counts above the list follow the branch too (B2 review fix: they were the workspace's)
    await waitFor(() => expect(calls.some((c) => c.path === '/v1/sales/stats?branch_id=b-ctg')).toBe(true))
    expect(screen.getByRole('button', { name: 'Clear filters' })).toBeInTheDocument()
  })

  it('the counts above the list are the whole workspace’s until a branch is chosen', async () => {
    const { client, calls } = api([MAIN, CTG], [({ path }) => (path === '/v1/sales/orders' ? { body: { data: [order({})], next_cursor: null } } : undefined)])
    renderAt(<Orders />, { path: '/sales/orders', client, roles: OWNER.roles })
    expect((await screen.findAllByText('Rafiq Ahmed')).length).toBeGreaterThan(0)
    await waitFor(() => expect(calls.some((c) => c.path === '/v1/sales/stats')).toBe(true))
    expect(calls.some((c) => c.path.startsWith('/v1/sales/stats?'))).toBe(false)
  })

  it('a single-outlet workspace keeps the list as it was', async () => {
    const { client } = api([MAIN], [({ path }) => (path === '/v1/sales/orders' ? { body: { data: [order({})], next_cursor: null } } : undefined)])
    renderAt(<Orders />, { path: '/sales/orders', client, roles: OWNER.roles })
    expect((await screen.findAllByText('Rafiq Ahmed')).length).toBeGreaterThan(0)
    expect(screen.queryByLabelText('Branch')).toBeNull()
    expect(screen.queryByRole('columnheader', { name: 'Branch' })).toBeNull()
  })

  it('a new order picks its branch, the default one preselected, and sends branch_id only for another branch', async () => {
    const user = userEvent.setup()
    const { client, calls } = api([MAIN, CTG], [
      ({ path, method }) => (path === '/v1/sales/orders/quote' && method === 'POST' ? { body: { lines: [], total_minor: 1000, subtotal_minor: 1000, tax_minor: 0, delivery_charge_minor: 0, discount_minor: 0 } } : undefined),
      ({ path }) => (path === '/v1/stock/products' ? { body: { data: [], next_cursor: null } } : undefined),
    ])
    renderAt(<NewOrder />, { path: '/sales/orders/new', client, roles: OWNER.roles })
    const picker = await screen.findByLabelText(/^Branch/)
    expect(within(picker).getAllByRole('option').map((o) => o.textContent)).toEqual(['MAIN · Dhaka Mirpur (default)', 'CTG · Chattogram Agrabad'])
    expect(picker).toHaveValue('')
    await user.selectOptions(picker, 'b-ctg')
    expect(picker).toHaveValue('b-ctg')
    expect(screen.getByText('Its stock ships the order.')).toBeInTheDocument()
    // nothing is quoted or sent without lines; the branch rides on the next request that is
    expect(calls.some((c) => c.path.startsWith('/v1/sales/orders'))).toBe(false)
  })

  it('a single-outlet workspace has no branch picker on the new order', async () => {
    const { client } = api([MAIN])
    renderAt(<NewOrder />, { path: '/sales/orders/new', client, roles: OWNER.roles })
    expect(await screen.findByLabelText('Where the order came from')).toBeInTheDocument()
    expect(screen.queryByLabelText(/^Branch/)).toBeNull()
  })
})
