import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Member } from '@owletly/sdk'
import { fakeApi, me, renderAt, type Handler } from '../../modules/connect/test/harness'
import { CTG, MAIN } from '../../modules/stock/test/branches'
import { Component as TeamPage, neverScoped } from './TeamPage'

const OWNER = { roles: ['owner'], permissions: ['*'] }
const MANAGER = { roles: ['branch_manager'], permissions: ['identity.user.read', 'identity.user.manage'], branch_ids: ['b-ctg'] }

const owner: Member = { id: 'u1', user_id: 'u1', email: 'owner@shop.test', name: 'Owner', roles: ['owner'], created_at: '', last_login_at: null, disabled_at: null, branch_ids: null }
const till: Member = { id: 'u2', user_id: 'u2', email: 'till@shop.test', name: 'Till', roles: ['cashier'], created_at: '', last_login_at: null, disabled_at: null, branch_ids: ['b-ctg'] }
const rider: Member = { id: 'u3', user_id: 'u3', email: 'rider@shop.test', name: '', roles: ['warehouse'], created_at: '', last_login_at: null, disabled_at: null, branch_ids: null }

function api(members: Member[], branches: typeof MAIN[], who: { roles: string[]; permissions: string[]; branch_ids?: string[] | null }, extra: Handler[] = []) {
  return fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...who, pack: 'BD' }) } : undefined),
    ({ path, method }) => (path === '/v1/identity/users' && method === 'GET' ? { body: { data: members, next_cursor: null } } : undefined),
    ({ path, method }) => (path === '/v1/stock/branches' && method === 'GET' ? { body: { data: branches } } : undefined),
    ...extra,
  ])
}

// Settings → Team (public beta, B2): members, roles and the branches each one works in.
describe('TeamPage (public beta, B2)', () => {
  it('knows who is never narrowed', () => {
    expect(neverScoped(['owner'])).toBe(true)
    expect(neverScoped(['admin', 'cashier'])).toBe(true)
    expect(neverScoped(['branch_manager', 'cashier'])).toBe(false)
  })

  it('lists members with their roles and branches once the workspace has two, and assigns branches', async () => {
    const user = userEvent.setup()
    const { client, calls } = api([owner, till, rider], [MAIN, CTG], OWNER, [
      ({ path, method, body }) => (path === '/v1/identity/users/u3' && method === 'PATCH' ? { body: { ...rider, ...(body as object) } } : undefined),
    ])
    renderAt(<TeamPage />, { path: '/settings/team', client, roles: OWNER.roles })
    expect(await screen.findByText('till@shop.test')).toBeInTheDocument()
    expect(screen.getByRole('columnheader', { name: 'Branches' })).toBeInTheDocument()
    expect(screen.getByText('Cashier')).toBeInTheDocument()
    expect(screen.getByText('Chattogram Agrabad')).toBeInTheDocument() // Till's branch
    expect(screen.getAllByText('Every branch')).toHaveLength(2) // the owner and the unscoped rider
    // owners get no assign button; the rider does
    expect(screen.queryByRole('button', { name: 'Assign branches to Owner' })).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Assign branches to rider@shop.test' }))
    const dialog = await screen.findByRole('dialog', { name: 'Branches for rider@shop.test' })
    await user.click(await within(dialog).findByRole('checkbox', { name: /CTG · Chattogram Agrabad/ }))
    await user.click(within(dialog).getByRole('button', { name: 'Save branches' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'PATCH' && c.path === '/v1/identity/users/u3')).toBeTruthy())
    expect(calls.find((c) => c.method === 'PATCH')!.body).toEqual({ branch_ids: ['b-ctg'] })
  })

  it('a single-outlet workspace shows no branch column', async () => {
    const { client } = api([owner, till], [MAIN], OWNER)
    renderAt(<TeamPage />, { path: '/settings/team', client, roles: OWNER.roles })
    expect(await screen.findByText('till@shop.test')).toBeInTheDocument()
    expect(screen.queryByRole('columnheader', { name: 'Branches' })).toBeNull()
    expect(screen.queryByRole('button', { name: /Assign branches/ })).toBeNull()
  })

  it('a branch manager may tick only their own branches and must keep one', async () => {
    const user = userEvent.setup()
    const { client } = api([till], [MAIN, CTG], MANAGER)
    renderAt(<TeamPage />, { path: '/settings/team', client, roles: MANAGER.roles })
    await user.click(await screen.findByRole('button', { name: 'Assign branches to Till' }))
    const dialog = await screen.findByRole('dialog', { name: 'Branches for Till' })
    // the default branch's label also carries "Default branch", so the boxes are found by their accessible name
    const main = await within(dialog).findByRole('checkbox', { name: /MAIN · Dhaka Mirpur/ })
    await waitFor(() => expect(main).toBeDisabled()) // once /me says which branches are the manager's
    const ctg = within(dialog).getByRole('checkbox', { name: /CTG · Chattogram Agrabad/ })
    expect(ctg).toBeChecked()
    await user.click(ctg)
    expect(within(dialog).getByRole('button', { name: 'Save branches' })).toBeDisabled()
    expect(within(dialog).getByText('A branch manager assigns at least one branch.')).toBeInTheDocument()
  })

  it('tells a plain member the page is for owners, admins and branch managers', async () => {
    const { client } = api([], [MAIN], { roles: ['sales'], permissions: ['sales.read'] })
    renderAt(<TeamPage />, { path: '/settings/team', client, roles: ['sales'] })
    expect(await screen.findByText('For owners, admins and branch managers')).toBeInTheDocument()
  })
})
