import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { screen } from '@testing-library/react'
import { fakeApi, me, renderAt } from '../modules/payments/test/harness'
import { HomePage } from './HomePage'

/** The week's sales as GET /v1/sales/stats answers it, in the given currency. */
function salesStats(currency: string) {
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
  }
}

function renderHome(tenant: { pack: 'BD' | 'INTL'; locale?: string; salesCurrency?: string }) {
  const body = me({ roles: ['owner'], permissions: ['sales.read'], pack: tenant.pack })
  if (tenant.locale) body.tenant.locale = tenant.locale
  const { client } = fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body } : undefined),
    ({ path }) => (path === '/v1/sales/stats' ? { body: salesStats(tenant.salesCurrency ?? body.tenant.currency) } : undefined),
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

  it('a workspace on Bengali locale gets the Bengali line whatever its pack', async () => {
    const { container } = renderHome({ pack: 'INTL', locale: 'bn-BD' })
    expect(await screen.findByText(/Figures count days in Dhaka time \(UTC\+6\)/)).toBeInTheDocument()
    expect(container.querySelector('[lang="bn"]')).not.toBeNull()
  })
})
