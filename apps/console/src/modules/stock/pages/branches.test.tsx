import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderAt } from '../../connect/test/harness'
import { CTG, MAIN, stockApi } from '../test/branches'
import { Component as Branches, hoursLabel } from './Branches'
import { Component as Moves } from './Moves'

const OWNER = { roles: ['owner'], permissions: ['*'] }

describe('Branches (public beta, B1)', () => {
  it('reads opening hours for people', () => {
    expect(hoursLabel({})).toBe('Hours not set')
    expect(hoursLabel({ sat: '10:00-21:00', sun: '10:00-21:00', fri: 'closed' })).toBe('10:00 to 21:00; closed Fri')
    expect(hoursLabel({ mon: 'closed' })).toBe('Closed; closed Mon')
  })

  it('lists the branches with the default first, its warehouse, BIN and hours, and never archives the default one', async () => {
    const user = userEvent.setup()
    const { client } = stockApi([CTG, MAIN])
    renderAt(<Branches />, { path: '/stock/branches', client, roles: OWNER.roles })
    const headings = await screen.findAllByRole('heading', { level: 3 })
    expect(headings.map((h) => h.textContent)).toEqual(['MAINDhaka Mirpur', 'CTGChattogram Agrabad'])
    expect(screen.getByText('Default')).toBeInTheDocument()
    expect(screen.getByText('BIN 004512789-0101')).toBeInTheDocument()
    expect(screen.getByText('No BIN')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'CTG, Chattogram Hub' })).toHaveAttribute('href', '/stock/inventory?warehouse=w-ctg')
    expect(screen.getByText(/10:00 to 21:00; closed Fri/)).toBeInTheDocument()
    expect(screen.getByText(/10:00 to 20:00/)).toBeInTheDocument()
    expect(screen.getAllByText('(Asia/Dhaka)')).toHaveLength(2)
    await user.click(screen.getByRole('button', { name: 'Actions for Dhaka Mirpur' }))
    expect(await screen.findByRole('menuitem', { name: 'Archive' })).toBeDisabled()
  })

  it('creates a branch with its trade licence, hours and an adopted warehouse', async () => {
    const user = userEvent.setup()
    const { client, calls } = stockApi([MAIN], [
      ({ path, method, body }) => (path === '/v1/stock/branches' && method === 'POST' ? { status: 201, body: { ...CTG, ...(body as object) } } : undefined),
    ])
    renderAt(<Branches />, { path: '/stock/branches', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'New branch' }))
    const dialog = await screen.findByRole('dialog', { name: 'New branch' })
    await user.type(within(dialog).getByLabelText(/^Code/), 'ctg')
    await user.type(within(dialog).getByLabelText(/^Name/), 'Chattogram Agrabad')
    await user.type(within(dialog).getByLabelText(/^Trade licence/), 'TRAD/CCC/118204/2026')
    await user.type(within(dialog).getByLabelText(/^Phone/), '+8801811000002')
    await user.type(within(dialog).getByLabelText('Saturday'), 'late')
    await user.click(within(dialog).getByRole('button', { name: 'Create branch' }))
    expect(await within(dialog).findByText('HH:MM-HH:MM, like 10:00-21:00, or closed.')).toBeInTheDocument()
    expect(calls.some((c) => c.method === 'POST')).toBe(false)
    await user.clear(within(dialog).getByLabelText('Saturday'))
    await user.type(within(dialog).getByLabelText('Saturday'), '10:00-21:00')
    await user.type(within(dialog).getByLabelText('Friday'), 'closed')
    await user.selectOptions(within(dialog).getByLabelText('Warehouse'), 'w-ctg')
    await user.click(within(dialog).getByRole('button', { name: 'Create branch' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'POST' && c.path === '/v1/stock/branches')).toBeTruthy())
    expect(calls.find((c) => c.method === 'POST')!.body).toMatchObject({
      code: 'CTG',
      name: 'Chattogram Agrabad',
      trade_licence: 'TRAD/CCC/118204/2026',
      phone: '+8801811000002',
      opening_hours: { sat: '10:00-21:00', fri: 'closed' },
      timezone: 'Asia/Dhaka',
      warehouse_id: 'w-ctg',
    })
    expect((calls.find((c) => c.method === 'POST')!.body as Record<string, unknown>).is_default).toBeUndefined()
  })

  it('the stock moves list filters by branch and shows the branch once the workspace has two', async () => {
    const user = userEvent.setup()
    const { client, calls } = stockApi([MAIN, CTG])
    renderAt(<Moves />, { path: '/stock/moves', client, roles: OWNER.roles })
    const filter = await screen.findByLabelText('Branch')
    expect(within(filter).getAllByRole('option').map((o) => o.textContent)).toEqual(['Every branch', 'MAIN · Dhaka Mirpur', 'CTG · Chattogram Agrabad'])
    expect(screen.getByRole('columnheader', { name: 'Branch' })).toBeInTheDocument()
    await user.selectOptions(filter, 'b-ctg')
    await waitFor(() => expect(calls.some((c) => c.path.startsWith('/v1/stock/moves?') && c.path.includes('branch_id=b-ctg'))).toBe(true))
    expect(screen.getByRole('button', { name: 'Clear filters' })).toBeInTheDocument()
  })

  it('a single-outlet workspace sees no branch filter or column', async () => {
    const { client } = stockApi([MAIN])
    renderAt(<Moves />, { path: '/stock/moves', client, roles: OWNER.roles })
    expect(await screen.findByLabelText('Location')).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByText('Loading…')).toBeNull())
    expect(screen.queryByLabelText('Branch')).toBeNull()
    expect(screen.queryByRole('columnheader', { name: 'Branch' })).toBeNull()
  })
})
