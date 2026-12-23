import { describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { fakeApi, me, renderAt } from '../../../connect/test/harness'
import { CTG, MAIN } from '../../../stock/test/branches'
import { ProfitLossReport } from './ProfitLoss'

const OWNER = { roles: ['owner'], permissions: ['*'] }

const pl = (branch: string | null) => ({
  company_id: 'c1',
  ...(branch ? { branch_id: branch } : {}),
  currency: 'BDT',
  from: '2026-11-01',
  to: '2026-11-30',
  sections: [{ key: 'revenue', title: 'Revenue', lines: [{ account_id: 'a1', code: '4100', name: 'Sales', amount_minor: branch ? 217_391 : 1_000_000 }], total_minor: branch ? 217_391 : 1_000_000 }],
  income_minor: branch ? 217_391 : 1_000_000,
  expense_minor: 0,
  gross_profit_minor: branch ? 217_391 : 1_000_000,
  operating_profit_minor: branch ? 217_391 : 1_000_000,
  net_profit_minor: branch ? 217_391 : 1_000_000,
  gross_margin_bps: 10_000,
  kpis: {},
})

// Public beta, track B1: the profit and loss of one branch
describe('Profit and loss by branch', () => {
  it('narrows the statement to the branch in the URL and back to the whole company', async () => {
    const user = userEvent.setup()
    const { client, calls } = fakeApi([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack: 'BD' }) } : undefined),
      ({ path }) => (path === '/v1/stock/branches' ? { body: { data: [MAIN, CTG] } } : undefined),
      ({ path }) => (path === '/v1/books/company' ? { body: { id: 'c1', fiscal_year_start: '2026-07-01', currency: 'BDT' } } : undefined),
      ({ path, url }) => (path === '/v1/books/reports/profit-and-loss' ? { body: pl(url.searchParams.get('branch_id')) } : undefined),
    ])
    renderAt(<ProfitLossReport />, { path: '/books/reports/profit-and-loss?from=2026-11-01&to=2026-11-30&branch=b-ctg', client, roles: OWNER.roles })
    await waitFor(() => expect(calls.some((c) => c.path.startsWith('/v1/books/reports/profit-and-loss?') && c.path.includes('branch_id=b-ctg'))).toBe(true))
    const filter = await screen.findByLabelText('Branch')
    expect(filter).toHaveValue('b-ctg')
    expect((await screen.findAllByText(/2,173\.91/)).length).toBeGreaterThan(0)
    await user.selectOptions(filter, '')
    await waitFor(() => expect(calls.some((c) => c.path.startsWith('/v1/books/reports/profit-and-loss?') && !c.path.includes('branch_id'))).toBe(true))
    expect((await screen.findAllByText(/10,000(\.00)?$/)).length).toBeGreaterThan(0)
  })
})
