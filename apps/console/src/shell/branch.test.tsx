import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { fakeApi, me, renderAt } from '../modules/connect/test/harness'
import { CTG, MAIN } from '../modules/stock/test/branches'
import { Component as Moves } from '../modules/stock/pages/Moves'
import { BranchSwitcher } from './BranchSwitcher'
import { setActiveBranch } from './branch'

const OWNER = { roles: ['owner'], permissions: ['*'] }
const CASHIER = { roles: ['cashier'], permissions: ['pos.sell', 'stock.read', 'sales.read'] }

function api(branches: typeof MAIN[], who: { roles: string[]; permissions: string[]; branch_ids?: string[] | null }) {
  return fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...who, pack: 'BD' }) } : undefined),
    ({ path, method }) => (path === '/v1/stock/branches' && method === 'GET' ? { body: { data: branches } } : undefined),
    ({ path }) => (path === '/v1/stock/warehouses' || path === '/v1/stock/locations' || path === '/v1/stock/products' || path === '/v1/stock/moves' ? { body: { data: [], next_cursor: null } } : undefined),
  ])
}

// Public beta, track B2: the shell's branch switcher and the pages' branch filters share one selection.
describe('branch switcher (public beta, B2)', () => {
  it('is hidden for a single-outlet workspace and offers every branch to an unscoped member', async () => {
    const one = api([MAIN], OWNER)
    const { unmount } = renderAt(<BranchSwitcher />, { path: '/', client: one.client, roles: OWNER.roles })
    await waitFor(() => expect(one.calls.some((c) => c.path === '/v1/stock/branches')).toBe(true))
    expect(screen.queryByLabelText('Branch')).toBeNull()
    unmount()

    const two = api([MAIN, CTG], OWNER)
    renderAt(<BranchSwitcher />, { path: '/', client: two.client, roles: OWNER.roles })
    const select = await screen.findByLabelText('Branch')
    expect(within(select).getAllByRole('option').map((o) => o.textContent)).toEqual(['Every branch', 'MAIN · Dhaka Mirpur', 'CTG · Chattogram Agrabad'])
  })

  it('a member narrowed to branches sees "All my branches" and a lone branch as a label', async () => {
    const two = api([MAIN, CTG], { ...CASHIER, branch_ids: ['b-main', 'b-ctg'] })
    const { unmount } = renderAt(<BranchSwitcher />, { path: '/', client: two.client, roles: CASHIER.roles })
    const select = await screen.findByLabelText('Branch')
    expect(within(select).getAllByRole('option')[0]!.textContent).toBe('All my branches')
    unmount()

    // the server lists only the cashier's branch: nothing to switch, the branch is named
    const one = api([CTG], { ...CASHIER, branch_ids: ['b-ctg'] })
    renderAt(<BranchSwitcher />, { path: '/', client: one.client, roles: CASHIER.roles })
    expect(await screen.findByTitle('Branch: CTG · Chattogram Agrabad')).toBeInTheDocument()
    expect(screen.queryByLabelText('Branch')).toBeNull()
  })

  it('the switcher and a page filter share the selection, and the URL wins while it is there', async () => {
    const user = userEvent.setup()
    const { client, calls } = api([MAIN, CTG], OWNER)
    renderAt(
      <>
        <BranchSwitcher />
        <Moves />
      </>,
      { path: '/stock/moves', client, roles: OWNER.roles },
    )
    await waitFor(() => expect(screen.getAllByLabelText('Branch')).toHaveLength(2))
    const selects = screen.getAllByLabelText('Branch')
    await user.selectOptions(selects[0]!, 'b-ctg')
    await waitFor(() => expect(calls.some((c) => c.path.startsWith('/v1/stock/moves?') && c.path.includes('branch_id=b-ctg'))).toBe(true))
    expect(selects[1]).toHaveValue('b-ctg')
    // the page's own picker clears both
    await user.selectOptions(selects[1]!, '')
    await waitFor(() => expect(selects[0]).toHaveValue(''))

    // a remembered selection: a page opened with its own ?branch= keeps the link's branch
    setActiveBranch('t1', 'b-ctg')
    const other = api([MAIN, CTG], OWNER)
    renderAt(<Moves />, { path: '/stock/moves?branch=b-main', client: other.client, roles: OWNER.roles })
    await waitFor(() => expect(other.calls.some((c) => c.path.startsWith('/v1/stock/moves?') && c.path.includes('branch_id=b-main'))).toBe(true))
  })
})
