import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import type { SalesStats, StatsWindow } from '@owletly/sdk/modules/sales'
import { fakeApi, me, renderAt } from '../../payments/test/harness'
import { Component as Dashboard } from './Dashboard'

const OWNER = { roles: ['owner'], permissions: ['*'] }

function win(over: Partial<StatsWindow> = {}): StatsWindow {
  return {
    from: '2026-11-18T13:00:00Z',
    to: '2026-11-19T13:00:00Z',
    orders: 2,
    by_status: [{ status: 'pending_verification', count: 2 }],
    gmv_minor: 9_000,
    aov_minor: 4_500,
    delivered: 0,
    refused: 0,
    returned: 0,
    cancelled: 0,
    delivery_rate: null,
    by_channel: [],
    delivered_gmv_minor: 0,
    pending_action: 2,
    ...over,
  }
}

/** An Australian shop's stats as the server answers since BUG-1025: AUD figures on Sydney days, a USD order apart. */
const auStats: SalesStats = {
  today: win({ other_currencies: [{ currency: 'USD', orders: 1, gmv_minor: 3_500 }] }),
  last_7_days: win(),
  last_30_days: win(),
  open_by_status: [],
  currency: 'AUD',
  generated_at: '2026-11-18T14:00:00Z',
  timezone: 'Australia/Sydney',
  business_date: '2026-11-19',
  delivery_charge: { model: 'merchant_shipping', currency: 'AUD', shipping_flat_rate_minor: 995, free_delivery_over_minor: 0, pickup_enabled: false },
}

function renderDashboard(stats: unknown) {
  const { client } = fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack: 'INTL' }) } : undefined),
    ({ path }) => (path === '/v1/sales/stats' ? { body: stats } : undefined),
    ({ path }) => (path === '/v1/sales/orders' ? { body: { data: [], next_cursor: '' } } : undefined),
  ])
  return renderAt(<Dashboard />, { path: '/sales', client, roles: OWNER.roles })
}

// BUG-1025: the dashboard said "Dhaka time" and the server added every currency's totals into one taka figure. It now
// names the zone the server counted the day in, and lists the period's orders in other currencies apart.
describe('<Dashboard> stats follow the workspace', () => {
  it('names the workspace’s day and the orders in other currencies the figures leave out', async () => {
    renderDashboard(auStats)
    expect(await screen.findByText(/Business day .*, Sydney time\./)).toBeInTheDocument()
    expect(document.body.textContent).not.toMatch(/Dhaka time/)
    const note = screen.getByText(/Not in these AUD figures:/)
    expect(note.textContent).toMatch(/Not in these AUD figures: 1 order in USD \((US)?\$35(\.00)? confirmed\)\./)
    expect(document.body.textContent).not.toMatch(/৳/)
  })

  it('an older server (no zone, no other currencies) is read as Dhaka days, with nothing listed apart', async () => {
    const old = { ...auStats, currency: 'BDT', timezone: undefined, today: win(), delivery_charge: { inside_dhaka_minor: 7_000, outside_dhaka_minor: 13_000 } }
    renderDashboard(old)
    expect(await screen.findByText(/Business day .*, Dhaka time\./)).toBeInTheDocument()
    expect(screen.queryByText(/Not in these/)).toBeNull()
  })
})
