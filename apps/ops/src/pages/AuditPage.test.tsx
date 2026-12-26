import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { AuditEntry } from '@owletly/sdk/modules/ops'
import { fakeCore, opsMe, renderOps, stubDialogs } from '../test/alphaHarness'
import { AuditPage } from './AuditPage'

beforeEach(stubDialogs)
afterEach(() => vi.unstubAllGlobals())

const entry = (over: Partial<AuditEntry>): AuditEntry => ({
  id: 'a1',
  at: '2026-12-25T04:00:00Z',
  actor: { type: 'user', id: 'u1', name: 'Nusrat Jahan' },
  tenant_id: null,
  action: 'sales.order.cancelled',
  resource: 'sales.order',
  resource_id: 'o1',
  ...over,
})
const ROWS = [
  entry({}),
  entry({ id: 'a2', actor: { type: 'agent', id: 'k9', name: 'pilot@dhaka-threads' }, action: 'sales.order.confirmed', request_id: 'pilot:p1' }),
]

describe('ops → Audit log, filtered by actor type (beta C2)', () => {
  it('asks for one actor type and shows the autopilot’s rows as agent', async () => {
    const user = userEvent.setup()
    const core = fakeCore([
      opsMe(['ops.audit.read', 'ops.tenant.read']),
      ({ path }) => (path === '/ops/v1/modules' ? { body: { data: [] } } : undefined),
      ({ path }) => (path === '/ops/v1/tenants' ? { body: { data: [], next_cursor: null } } : undefined),
      ({ path, query }) =>
        path === '/ops/v1/audit' ? { body: { data: ROWS.filter((r) => !query.get('actor_type') || r.actor.type === query.get('actor_type')), next_cursor: null } } : undefined,
    ])
    renderOps(<AuditPage />, { core, path: '/audit' })
    expect(await screen.findByText('Nusrat Jahan')).toBeInTheDocument()
    await user.selectOptions(screen.getByLabelText('Actor type'), 'agent')
    await waitFor(() => expect(core.calls.some((c) => c.path === '/ops/v1/audit' && c.query.get('actor_type') === 'agent')).toBe(true))
    expect(await screen.findByText('pilot@dhaka-threads')).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByText('Nusrat Jahan')).toBeNull())
    expect(screen.getByText('agent')).toBeInTheDocument()
  })
})
