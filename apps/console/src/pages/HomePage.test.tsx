import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { screen, within } from '@testing-library/react'
import { fakeApi, me, renderAt } from '../modules/payments/test/harness'
import { HomePage } from './HomePage'

/** The week's sales as GET /v1/sales/stats answers it, in the given currency (and day zone; none from older servers). */
function salesStats(currency: string, timezone?: string) {
  const w = (orders: number, gmv: number) => ({
    from: '2026-12-06T00:00:00Z',
    to: '2026-12-13T00:00:00Z',
    orders,
    by_status: [],
    gmv_minor: gmv,
    aov_minor: orders ? Math.round(gmv / orders) : 0,
    delivered: 0,
    refused: 0,
    returned: 0,
    cancelled: 0,
    delivery_rate: null,
    by_channel: [],
    delivered_gmv_minor: 0,
    pending_action: 0,
  })
  return {
    today: w(2, 1_250_000),
    last_7_days: w(9, 5_400_000),
    last_30_days: w(30, 18_000_000),
    open_by_status: [],
    currency,
    generated_at: '2026-12-12T14:30:00Z',
    business_date: '2026-12-12',
    delivery_charge: { inside_dhaka_minor: 0, outside_dhaka_minor: 0 },
    ...(timezone ? { timezone } : {}),
  }
}

/** The home page with sales and pulse, each answering in its day zone (none: a server from before it named one). */
function renderWeek(salesZone: string | undefined, pulseZone: string | undefined, pack: 'BD' | 'INTL' = 'INTL') {
  const body = me({ roles: ['owner'], permissions: ['sales.read', 'pulse.read'], pack })
  const currency = body.tenant.currency
  const week = pulseWeek()
  const range = pulseZone ? { ...week.range, timezone: pulseZone } : week.range
  const { client, calls } = fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body } : undefined),
    ({ path }) => (path === '/v1/sales/stats' ? { body: salesStats(currency, salesZone) } : undefined),
    ({ path }) => (path === '/v1/pulse/overview' ? { body: { ...week, range, currency } } : undefined),
    ({ path }) => (path === '/v1/pulse/alerts' ? { body: { data: [], next_cursor: '' } } : undefined),
  ])
  return { ...renderAt(<HomePage />, { path: '/', client, roles: ['owner'] }), calls }
}

function renderHome(tenant: { pack: 'BD' | 'INTL'; locale?: string; salesCurrency?: string; salesZone?: string; permissions?: string[] }) {
  const body = me({ roles: ['owner'], permissions: tenant.permissions ?? ['sales.read'], pack: tenant.pack })
  if (tenant.locale) body.tenant.locale = tenant.locale
  const { client } = fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body } : undefined),
    ({ path }) => (path === '/v1/sales/stats' ? { body: salesStats(tenant.salesCurrency ?? body.tenant.currency, tenant.salesZone) } : undefined),
  ])
  return renderAt(<HomePage />, { path: '/', client, roles: ['owner'] })
}

// BUG-0465: the home page was fixed to Dhaka (hour, date line, footer), always added a Bengali date and defaulted money
// to BDT, so an Australian workspace read "Dhaka", a Bengali line and ৳ amounts.
describe('<HomePage> follows the workspace clock, pack and currency', () => {
  beforeEach(() => {
    // 20:30 on Saturday 12 Dec in Dhaka (UTC+6) is 01:30 on Sunday 13 Dec in Sydney (UTC+11 in December)
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-12T14:30:00Z'))
  })
  afterEach(() => vi.useRealTimers())

  it('an Australian workspace sees Sydney time, no Bengali date and no ৳', async () => {
    const { container } = renderHome({ pack: 'INTL', locale: 'en-AU' })
    // the sales figures came in AUD and are shown in AUD
    expect(await screen.findByText('Placed value')).toBeInTheDocument()
    expect(screen.getByText(/^Sunday,? 13 December 2026, Sydney$/)).toBeInTheDocument()
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(/^Working late/)
    expect(container.textContent).toMatch(/AUD/)
    expect(container.textContent).not.toMatch(/৳/)
    expect(container.querySelector('[lang="bn"]')).toBeNull()
    // BUG-0465 (review): the figures are not in Sydney time. Pulse and sales count Dhaka days on the server, so at 01:30
    // on Sunday in Sydney "today" is still Saturday in Dhaka: the footer says how days are counted instead of claiming
    // the workspace's zone, and that is the only place Dhaka is named
    const note = 'Figures count days in Dhaka time (UTC+6); money in AUD.'
    expect(screen.getByText(new RegExp(`${note.replace(/[().+]/g, '\\$&')}$`))).toBeInTheDocument()
    expect(container.textContent).not.toMatch(/Sydney time/)
    expect(container.textContent!.replace(note, '')).not.toMatch(/Dhaka/)
  })

  it('names the currency the figures came in, not one they were not shown in', async () => {
    // a sales answer in another currency than the workspace's is shown in that currency, and the footer agrees with it
    renderHome({ pack: 'INTL', locale: 'en-AU', salesCurrency: 'USD' })
    expect(await screen.findByText(/money in USD\.$/)).toBeInTheDocument()
    expect(screen.queryByText(/money in AUD/)).not.toBeInTheDocument()
  })

  // BUG-1048: the Order risk card shows the return fees avoided in the shield stats' currency, and the footer named only
  // the sales and pulse currencies, so it could say "money in AUD" under an amount in another currency
  it('names the Order risk card’s currency when it shows money', async () => {
    const shieldStats = (currency: string, savings: number) => ({
      from: '2026-11-12T14:30:00Z',
      to: '2026-12-12T14:30:00Z',
      currency,
      assessed: 12,
      decisions: { auto_approve: 8, voice_confirm: 3, advance_fee: 1 },
      decision_basis: {},
      avg_score: 0.2,
      delivered: 9,
      refused: 1,
      returned: 0,
      refusal_rate: 0.1,
      bands: [],
      verification_states: {},
      voice_calls: { confirmed: 3, no_answer: 1 },
      advance_fees: { requested: 1, paid: 1, expired: 0, refunded: 0, unallocated: 0, collected_minor: 5000, conversion_permil: 1000 },
      shipments: {},
      prevented_rto: 1.2,
      return_cost_minor: 15000,
      savings_estimate_minor: savings,
      return_fees_minor: 0,
      network_participation: false,
    })
    const render = (currency: string, savings: number) => {
      const body = me({ roles: ['owner'], permissions: ['sales.read', 'shield.read'], pack: 'INTL' })
      body.tenant.locale = 'en-AU'
      const { client } = fakeApi([
        ({ path }) => (path === '/v1/identity/me' ? { body } : undefined),
        ({ path }) => (path === '/v1/sales/stats' ? { body: salesStats('AUD') } : undefined),
        ({ path }) => (path === '/v1/shield/stats' ? { body: shieldStats(currency, savings) } : undefined),
      ])
      return renderAt(<HomePage />, { path: '/', client, roles: ['owner'] })
    }
    const { unmount } = render('USD', 18000)
    expect(await screen.findByText(/of return fees avoided/)).toBeInTheDocument()
    expect(await screen.findByText(/money in AUD and USD\.$/)).toBeInTheDocument()
    unmount()
    // no saving on the card: no money of shield's to name
    render('USD', 0)
    expect(await screen.findByText(/Calls: 3 confirmed, 1 not answered\./)).toBeInTheDocument()
    expect(await screen.findByText(/money in AUD\.$/)).toBeInTheDocument()
    expect(screen.queryByText(/of return fees avoided/)).not.toBeInTheDocument()
  })

  // BUG-1502: shield's figures are the whole workspace's and a branch-scoped member is refused them (403
  // branch_forbidden): the home page does not ask for them, so it shows no failed Order risk card either
  it('does not ask a branch-scoped member’s shield for the workspace’s figures', async () => {
    const body = { ...me({ roles: ['branch_manager'], permissions: ['sales.read', 'shield.read'], pack: 'BD' }), branch_ids: ['b-ctg'] }
    const { client, calls } = fakeApi([
      ({ path }) => (path === '/v1/identity/me' ? { body } : undefined),
      ({ path }) => (path === '/v1/sales/stats' ? { body: salesStats('BDT') } : undefined),
    ])
    renderAt(<HomePage />, { path: '/', client, roles: ['branch_manager'] })
    expect(await screen.findByText(/Figures in Dhaka time/)).toBeInTheDocument()
    expect(calls.some((c) => c.path === '/v1/sales/stats')).toBe(true)
    expect(calls.some((c) => c.path === '/v1/shield/stats')).toBe(false)
    expect(screen.queryByText(/Order risk/)).not.toBeInTheDocument()
  })

  it('a Bangladesh workspace keeps Dhaka time and its Bengali date line', async () => {
    const { container } = renderHome({ pack: 'BD' })
    expect(await screen.findByText(/Figures in Dhaka time; money in BDT\./)).toBeInTheDocument()
    expect(screen.getByText(/^Saturday,? 12 December 2026, Dhaka$/)).toBeInTheDocument()
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(/^Good evening/)
    const bn = container.querySelector('[lang="bn"]')
    expect(bn).not.toBeNull()
    expect(bn!.textContent).toMatch(/২০২৬/)
    expect(await screen.findByText('Placed value')).toBeInTheDocument()
    expect(container.textContent).toMatch(/৳/)
  })

  // BUG-1025: sales stats count the workspace's days and say which zone; since BUG-1043 pulse does too (its range names
  // the zone). The footer names the workspace's zone when every figure on the page follows it, and Dhaka for the ones
  // an older server still counts in Dhaka days
  it('names the zone sales and profit count days in', async () => {
    const { unmount } = renderHome({ pack: 'INTL', locale: 'en-AU', salesZone: 'Australia/Sydney' })
    expect(await screen.findByText(/Figures in Sydney time; money in AUD\.$/)).toBeInTheDocument()
    unmount()
    const sydney = renderWeek('Australia/Sydney', 'Australia/Sydney')
    expect(await screen.findByText(/Figures in Sydney time; money in AUD\.$/)).toBeInTheDocument()
    sydney.unmount()
    renderWeek('Australia/Sydney', undefined) // a pulse from before BUG-1043 names no zone: Dhaka days
    expect(await screen.findByText(/Sales figures in Sydney time, profit figures count days in Dhaka time \(UTC\+6\); money in AUD\.$/)).toBeInTheDocument()
  })

  // BUG-1043: the week asked of pulse ended on the Dhaka day, so between 00:00 and 05:00 in Sydney the home page showed
  // Sunday's date and counted Saturday's figures. The week is the workspace's seven days
  it("asks pulse for the workspace's week", async () => {
    const au = renderWeek('Australia/Sydney', 'Australia/Sydney')
    expect(await screen.findByText(/Figures in Sydney time/)).toBeInTheDocument()
    expect(au.calls.some((c) => c.path === '/v1/pulse/overview?from=2026-12-07&to=2026-12-13')).toBe(true)
    au.unmount()
    const bd = renderWeek('Asia/Dhaka', 'Asia/Dhaka', 'BD')
    expect(await screen.findByText(/Figures in Dhaka time/)).toBeInTheDocument()
    expect(bd.calls.some((c) => c.path === '/v1/pulse/overview?from=2026-12-06&to=2026-12-12')).toBe(true)
  })

  it('a workspace on Bengali locale gets the Bengali line whatever its pack', async () => {
    const { container } = renderHome({ pack: 'INTL', locale: 'bn-BD' })
    expect(await screen.findByText(/Figures count days in Dhaka time \(UTC\+6\)/)).toBeInTheDocument()
    expect(container.querySelector('[lang="bn"]')).not.toBeNull()
  })
})

/**
 * An Australian shop's stats as the server answers since BUG-1025: every window's figures in AUD, its USD marketplace
 * orders listed apart per currency (with their channels since the review). Today the only orders are USD ones.
 */
function mixedStats() {
  const w = (over: Record<string, unknown>) => ({
    from: '2026-12-06T13:00:00Z',
    to: '2026-12-13T13:00:00Z',
    orders: 0,
    by_status: [],
    gmv_minor: 0,
    aov_minor: 0,
    delivered: 0,
    refused: 0,
    returned: 0,
    cancelled: 0,
    delivery_rate: null,
    by_channel: [],
    delivered_gmv_minor: 0,
    pending_action: 0,
    other_currencies: [],
    ...over,
  })
  const usd = (orders: number, gmv: number) => ({ currency: 'USD', orders, gmv_minor: gmv, by_channel: [{ channel: 'marketplace', orders, gmv_minor: gmv }] })
  return {
    today: w({ other_currencies: [usd(2, 7_000)] }),
    last_7_days: w({
      orders: 4,
      gmv_minor: 15_500,
      aov_minor: 3_875,
      by_channel: [
        { channel: 'web', orders: 3, gmv_minor: 13_500 },
        { channel: 'marketplace', orders: 1, gmv_minor: 2_000 },
      ],
      other_currencies: [usd(4, 14_000)],
    }),
    last_30_days: w({ orders: 4, gmv_minor: 15_500, other_currencies: [usd(4, 14_000)] }),
    open_by_status: [],
    currency: 'AUD',
    generated_at: '2026-12-12T14:30:00Z',
    timezone: 'Australia/Sydney',
    business_date: '2026-12-13',
    delivery_charge: { model: 'merchant_shipping', currency: 'AUD', shipping_flat_rate_minor: 995, free_delivery_over_minor: 0, pickup_enabled: false },
  }
}

/** Pulse's week with profit on, in AUD. */
function pulseWeek() {
  const tiles = {
    carts: 0,
    orders: 8,
    delivered: 3,
    refused: 0,
    cancelled: 0,
    gmv_minor: 29_500,
    ad_spend_minor: 0,
    conversations: 0,
    conversion_bp: 0,
    delivery_rate_bp: 10_000,
    rto_rate_bp: 0,
    aov_minor: 3_688,
    cpa_minor: 0,
    profit: { net_revenue_minor: 12_000, cogs_minor: 4_000, shipping_minor: 1_000, rto_cost_minor: 0, fees_minor: 0, packaging_minor: 0, net_profit_minor: 7_000, margin_bp: 5_833, roas: 0 },
  }
  return {
    range: { from: '2026-12-06', to: '2026-12-12', days: 7 },
    previous_range: { from: '2026-11-29', to: '2026-12-05', days: 7 },
    currency: 'AUD',
    profit_enabled: true,
    totals: tiles,
    previous_totals: tiles,
    series: [],
    freshness: { kpis_computed_at: null, ads_synced_at: null, ads_synced_through: null, ad_accounts: 0, ad_account_errors: 0 },
  }
}

function renderMixed(permissions: string[]) {
  const body = me({ roles: ['owner'], permissions, pack: 'INTL' })
  body.tenant.locale = 'en-AU'
  const { client } = fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body } : undefined),
    ({ path }) => (path === '/v1/sales/stats' ? { body: mixedStats() } : undefined),
    ({ path }) => (path === '/v1/pulse/overview' ? { body: pulseWeek() } : undefined),
    ({ path }) => (path === '/v1/pulse/alerts' ? { body: { data: [], next_cursor: '' } } : undefined),
  ])
  return renderAt(<HomePage />, { path: '/', client, roles: ['owner'] })
}

// BUG-1025 (review): the sales stats count each window in the workspace's currency and list orders in other currencies
// apart, but the home page read only the workspace currency's figures. An AUD shop whose only orders today were USD
// marketplace orders read "0 orders so far", and the marketplace channel vanished from the week's channel mix (before
// the fix the counts were right and only the money was mislabelled). The cards now count every currency's orders and
// name each currency's money, never adding currencies together.
describe('<HomePage> counts orders in every currency and names their money apart', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-12T14:30:00Z'))
  })
  afterEach(() => vi.useRealTimers())

  it('Orders today counts the USD orders and the sales week names them apart', async () => {
    renderMixed(['sales.read'])
    const today = await screen.findByRole('region', { name: 'Orders today' })
    expect(await within(today).findByText('orders so far')).toBeInTheDocument()
    expect(within(today).getByText('2')).toBeInTheDocument()
    expect(today.textContent).toMatch(/(US)?\$70(\.00)? placed, most on Marketplace\./)
    expect(today.textContent).not.toMatch(/0 orders so far|A\$0/)
    // the week's AUD figures stay AUD; the USD orders are named, never added in
    expect(screen.getByText('Placed value').parentElement).toHaveTextContent(/A?\$155(\.00)?4 orders/)
    const apart = screen.getByText(/Not in these AUD figures:/)
    expect(apart.textContent).toMatch(/Not in these AUD figures: 4 orders in USD \((US)?\$140(\.00)? confirmed\)\.$/)
    // the footer names the money shown in both currencies
    expect(screen.getByText(/money in AUD and USD\.$/)).toBeInTheDocument()
  })

  it('the week’s channel mix counts every currency’s orders per channel, with each currency’s value', async () => {
    renderMixed(['sales.read', 'pulse.read'])
    expect(await screen.findByText('Where the week’s orders came from')).toBeInTheDocument()
    const rows = [...screen.getByText('Where the week’s orders came from').parentElement!.querySelectorAll('li')].map((li) => li.textContent)
    // 1 AUD + 4 USD marketplace orders outrank the 3 AUD web orders, and their amounts stay apart
    expect(rows).toHaveLength(2)
    expect(rows[0]).toMatch(/^Marketplace5 orders, A\$20(\.00)? and (US)?\$140(\.00)?$/)
    expect(rows[1]).toMatch(/^Web checkout3 orders, A\$135(\.00)?$/)
    expect(screen.getByText(/money in AUD and USD\.$/)).toBeInTheDocument()
  })

  it('a shop in one currency reads as before', async () => {
    renderHome({ pack: 'INTL', locale: 'en-AU' })
    const today = await screen.findByRole('region', { name: 'Orders today' })
    expect(await within(today).findByText('orders so far')).toBeInTheDocument()
    expect(today.textContent).toMatch(/A\$12,500(\.00)? placed\./)
    expect(screen.queryByText(/Not in these/)).toBeNull()
    expect(screen.getByText(/money in AUD\.$/)).toBeInTheDocument()
  })
})
