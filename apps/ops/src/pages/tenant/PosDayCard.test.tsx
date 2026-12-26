import { afterEach, describe, expect, it, vi } from 'vitest'
import { MemoryRouter } from 'react-router'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createClient } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import type { TenantDetail } from '@owletly/sdk/modules/ops'
import type { PosDay, PosDayFigures } from '@owletly/sdk/modules/pos'
import { ToastProvider } from '@owletly/ui'
import { AccessReasonProvider } from '../../lib/access'
import { PosDayCard } from './PosDayCard'

// B5: the ops tenant page reads a workspace's POS day on the operator's request (an audited read with the access
// reason), never on opening the tenant, and words whether it reconciles and what awaits the merchant's statement.

const TID = '01a21b99-f650-7e9f-bb2e-963f84cd79f2'

const tenant = (pos: boolean | undefined) =>
  ({ id: TID, slug: 'dhaka-threads', name: 'Dhaka Threads Ltd.', status: 'active', country: 'BD', currency: 'BDT', timezone: 'Asia/Dhaka',
    modules: pos === undefined ? {} : { pos }, module_states: [], kill_switches: [] }) as unknown as TenantDetail

const figures = (o: Partial<PosDayFigures>): PosDayFigures => ({
  branch_id: null, branch_name: '', sessions: 1, open_sessions: 0, sales_count: 3, sales_minor: 430_000, returns_count: 0, refunds_minor: 0,
  net_minor: 430_000, till_cash_minor: 150_000, recorded_receipts_minor: 280_000, difference_minor: 0, reconciled: true, confirmed_minor: 145_000,
  confirmed_count: 1, awaiting_minor: 135_000, awaiting_count: 1, expected_cash_minor: 350_000, counted_cash_minor: 349_500, variance_minor: -500,
  oversold_sales: 0, late_sales: 0,
  methods: [
    { method: 'cash', count: 1, payments_minor: 150_000, refunds_minor: 0, net_minor: 150_000, confirmed_minor: 0, confirmed_count: 0, awaiting_minor: 0, awaiting_count: 0 },
    { method: 'merchant_bkash_qr', count: 1, payments_minor: 145_000, refunds_minor: 0, net_minor: 145_000, confirmed_minor: 145_000, confirmed_count: 1, awaiting_minor: 0, awaiting_count: 0 },
    { method: 'merchant_card_terminal', count: 1, payments_minor: 135_000, refunds_minor: 0, net_minor: 135_000, confirmed_minor: 0, confirmed_count: 0, awaiting_minor: 135_000, awaiting_count: 1 },
  ],
  ...o,
})

function fakeApi() {
  const calls: string[] = []
  const json = (status: number, body: unknown) =>
    new Response(JSON.stringify(body), { status, headers: { 'content-type': status >= 400 ? 'application/problem+json' : 'application/json' } })
  const fetchFn = vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url, 'http://ops.test')
    calls.push(url.pathname + url.search)
    if (url.pathname === `/ops/v1/tenants/${TID}/pos/day`) {
      if (!url.searchParams.get('reason'))
        return json(400, { type: 'about:blank', title: 'reason required', status: 400, code: 'validation_failed', detail: 'reason required',
          errors: [{ field: 'reason', code: 'required', message: 'say why' }] })
      const day: PosDay = { date: url.searchParams.get('date') ?? '2026-12-25', timezone: 'Asia/Dhaka', currency: 'BDT', statements_available: true,
        total: figures({}), branches: [figures({ branch_id: 'b1', branch_name: 'Mirpur' }), figures({ branch_id: 'b2', branch_name: 'Agrabad',
          reconciled: false, difference_minor: -20_000 })] }
      return json(200, day)
    }
    return json(404, { type: 'about:blank', title: 'Not Found', status: 404, code: 'route_not_found' })
  })
  return { calls, client: createClient({ baseUrl: 'http://ops.test', fetch: fetchFn as unknown as typeof fetch, retries: 0 }) }
}

function renderCard(pos: boolean | undefined, reason = '') {
  if (reason) window.sessionStorage.setItem('owletly.ops.access-reason', reason)
  const api = fakeApi()
  const view = render(
    <MemoryRouter>
      <OwletlyProvider client={api.client}>
        <AccessReasonProvider>
          <ToastProvider>
            <PosDayCard t={tenant(pos)} />
          </ToastProvider>
        </AccessReasonProvider>
      </OwletlyProvider>
    </MemoryRouter>,
  )
  return { ...api, view }
}

afterEach(() => window.sessionStorage.clear())

describe('<PosDayCard> (owlERP POS day, B5)', () => {
  it('reads nothing on opening the tenant; on request reads the day with the reason and words it', async () => {
    const user = userEvent.setup()
    const api = renderCard(true, 'INC-0101 till short')
    expect(screen.getByRole('heading', { name: /POS day/ })).toBeInTheDocument()
    expect(api.calls).toEqual([])
    await user.type(screen.getByLabelText(/^Day/), '2026-12-24')
    await user.click(screen.getByRole('button', { name: 'Read the day' }))
    const total = await screen.findByLabelText('2026-12-24 (Asia/Dhaka)')
    expect(api.calls).toEqual([`/ops/v1/tenants/${TID}/pos/day?date=2026-12-24&reason=INC-0101+till+short`])
    expect(within(total).getByText('Reconciled, statements pending')).toBeInTheDocument()
    expect(within(total).getByText(/^1 wallet or card receipt \(/)).toBeInTheDocument()
    const methods = within(total).getByRole('list', { name: 'By method' })
    expect(within(methods).getByText('bKash (merchant’s own QR)')).toBeInTheDocument()
    expect(within(methods).getByText(/1 on a statement, 0 awaiting/)).toBeInTheDocument()
    expect(within(total).getByText(/variance .*5 short/)).toBeInTheDocument()
    // two branches: a row each, the one whose records disagree flagged
    const branches = screen.getByRole('list', { name: 'By branch' })
    expect(within(within(branches).getByLabelText('Agrabad')).getByText(/^Off by /)).toBeInTheDocument()
    expect(within(branches).getByLabelText('Mirpur')).toBeInTheDocument()
  })

  it('without an access reason shows owletly-core’s refusal', async () => {
    const user = userEvent.setup()
    const api = renderCard(true)
    await user.click(screen.getByRole('button', { name: 'Read the day' }))
    await waitFor(() => expect(api.calls).toEqual([`/ops/v1/tenants/${TID}/pos/day`]))
    expect(await screen.findByText(/reason required/i)).toBeInTheDocument()
  })

  it('says when POS is off for the tenant and shows nothing when the build has no POS', () => {
    renderCard(false)
    expect(screen.getByText('owlERP POS is off for this tenant.')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Read the day' })).toBeNull()
    const none = renderCard(undefined)
    expect(none.view.container).toBeEmptyDOMElement()
  })
})
