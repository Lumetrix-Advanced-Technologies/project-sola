import { beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { fakeCore, opsMe, renderOps, stubDialogs, type Handler } from '../../test/alphaHarness'
import { PrivacyPage } from './PrivacyPage'

beforeEach(() => stubDialogs())

const tenants: Handler = ({ path }) => (path === '/ops/v1/tenants' ? { body: { data: [{ id: 'w-1', slug: 'shop-a', name: 'Shop A' }], next_cursor: null } } : undefined)
const scheduledFor = new Date(Date.now() + 20 * 86400_000).toISOString()

function closures(rows: Record<string, unknown>[]): Handler {
  return ({ path, method }) => (method === 'GET' && path === '/ops/v1/privacy/closures' ? { body: { data: rows } } : undefined)
}
const exportsList: Handler = ({ path }) =>
  path === '/ops/v1/privacy/exports'
    ? { body: { data: [{ id: 'x1', workspace_id: 'w-1', status: 'ready', requested_by: 'u1', requested_at: new Date().toISOString(), expires_at: scheduledFor, size_bytes: 4096, row_count: 300, modules: ['identity'] }] } }
    : undefined

describe('the ops Privacy page (E7)', () => {
  it('lists closures with the waiting purge called out, and the exports without a link', async () => {
    const core = fakeCore([
      opsMe(['ops.tenant.read']),
      tenants,
      closures([
        { workspace_id: 'w-1', slug: 'shop-a', status: 'scheduled', requested_by: 'u1', requested_at: new Date().toISOString(), scheduled_for: scheduledFor, rows_deleted: 0, kept: [], updated_at: new Date().toISOString() },
        { workspace_id: 'w-2', slug: 'shop-b', status: 'purging', requested_by: 'u2', requested_at: new Date().toISOString(), scheduled_for: new Date().toISOString(), rows_deleted: 0, kept: [], error: 'waiting for the owner database connection: no owner url', updated_at: new Date().toISOString() },
      ]),
      exportsList,
    ])
    renderOps(<PrivacyPage />, { core, path: '/privacy' })
    expect(await screen.findByRole('alert')).toHaveTextContent(/1 purge is waiting/)
    expect(screen.getByRole('alert')).toHaveTextContent(/waiting for the owner database connection/)
    // the badges (the filter's options carry the same words)
    const table = (await screen.findAllByRole('table'))[0]!
    expect(within(table).getByText('Scheduled')).toBeInTheDocument()
    expect(within(table).getByText('Deleting')).toBeInTheDocument()
    expect(screen.getAllByText('Shop A').length).toBeGreaterThanOrEqual(1) // the closure's and the export's workspace, named from the tenant list
    expect(await screen.findByText(/4 KB · 300 rows/)).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: /download/i })).not.toBeInTheDocument()
    // read-only operators see the cancel but cannot use it
    expect(screen.getByRole('button', { name: 'Cancel closure' })).toBeDisabled()
    const q = core.calls.find((c) => c.path === '/ops/v1/privacy/closures')
    expect(q?.query.get('status')).toBe('pending_confirmation,scheduled,purging')
    expect(q?.query.get('limit')).toBe('100')
  })

  it('cancels a scheduled closure with the ticket as the reason', async () => {
    let cancelled: unknown
    const core = fakeCore([
      opsMe(['ops.tenant.read', 'ops.tenant.manage']),
      tenants,
      closures([{ workspace_id: 'w-1', slug: 'shop-a', status: 'scheduled', requested_by: 'u1', requested_at: new Date().toISOString(), scheduled_for: scheduledFor, rows_deleted: 0, kept: [], updated_at: new Date().toISOString() }]),
      exportsList,
      ({ path, method, body }) => {
        if (method !== 'POST' || path !== '/ops/v1/privacy/closures/w-1/cancel') return undefined
        cancelled = body
        return { body: { workspace_id: 'w-1', slug: 'shop-a', status: 'cancelled', cancelled_by: 'operator:ops@owletly.com', cancel_reason: (body as { reason: string }).reason, rows_deleted: 0, kept: [] } }
      },
    ])
    renderOps(<PrivacyPage />, { core, path: '/privacy' })
    await userEvent.click(await screen.findByRole('button', { name: 'Cancel closure' }))
    const dialog = await screen.findByRole('dialog')
    // a reason is required
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel the closure' }))
    expect(await within(dialog).findByText(/Give the ticket/)).toBeInTheDocument()
    await userEvent.type(within(dialog).getByLabelText(/Reason/), 'PRIV-12: owner wrote to privacy@')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel the closure' }))
    await waitFor(() => expect(cancelled).toEqual({ reason: 'PRIV-12: owner wrote to privacy@' }))
  })

  it('filters by status', async () => {
    const core = fakeCore([opsMe(['ops.tenant.read']), tenants, closures([]), exportsList])
    renderOps(<PrivacyPage />, { core, path: '/privacy' })
    expect(await screen.findByText('No closure in progress.')).toBeInTheDocument()
    await userEvent.selectOptions(screen.getByLabelText('Closure status'), 'done')
    await waitFor(() => expect(core.calls.some((c) => c.path === '/ops/v1/privacy/closures' && c.query.get('status') === 'done')).toBe(true))
    expect(await screen.findByText('No closure with this status.')).toBeInTheDocument()
  })
})
