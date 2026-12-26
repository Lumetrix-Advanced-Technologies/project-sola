import { describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import { fakeApi, me, renderAt } from '../../payments/test/harness'
import { Component as Overview } from './Overview'

// BUG-1502 review: shield's figures (GET /v1/shield/stats) are the whole workspace's and core refuses them to a
// branch-scoped member (403 branch_forbidden). The Order risk landing page does not ask for them for such a member,
// so it shows no failed load with a Retry that can never succeed; it explains why, keeps the narrowed review queue
// ("Waiting on you") and hides the Calibration tab. A member who reaches every branch gets the figures as before.

const verifications = { data: [{ id: 'v1', order_id: 'o1', state: 'manual_review' }], next_cursor: null }

function api(body: ReturnType<typeof me> & { branch_ids?: string[] }) {
  return fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body } : undefined),
    ({ path }) => (path === '/v1/shield/verifications' ? { body: verifications } : undefined),
    ({ path }) => (path === '/v1/shield/shipments' || path === '/v1/sales/orders' ? { body: { data: [], next_cursor: null } } : undefined),
  ])
}

describe('the Order risk overview', () => {
  it('does not ask a branch-scoped member for the workspace’s figures', async () => {
    const body = { ...me({ roles: ['branch_manager'], permissions: ['sales.read', 'shield.read'], pack: 'BD' }), branch_ids: ['b-ctg'] }
    const { client, calls } = api(body)
    renderAt(<Overview />, { path: '/shield', client, roles: ['branch_manager'] })
    expect(await screen.findByText(/The risk numbers cover every branch of the workspace/)).toBeInTheDocument()
    expect(screen.getByText('Waiting on you')).toBeInTheDocument()
    await waitFor(() => expect(calls.some((c) => c.path.startsWith('/v1/shield/verifications?'))).toBe(true))
    expect(calls.some((c) => c.path.startsWith('/v1/shield/stats'))).toBe(false)
    expect(screen.queryByText('The risk numbers did not load')).not.toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Calibration' })).not.toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Open verification' })).toHaveAttribute('href', '/shield/verification')
  })

  it('asks for the period, the previous period and the weekly trend for a member who reaches every branch', async () => {
    const { client, calls } = api(me({ roles: ['owner'], permissions: ['*'], pack: 'BD' }))
    renderAt(<Overview />, { path: '/shield', client, roles: ['owner'] })
    await waitFor(() => expect(calls.filter((c) => c.path.startsWith('/v1/shield/stats')).length).toBe(14))
    expect(screen.queryByText(/The risk numbers cover every branch/)).not.toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Calibration' })).toBeInTheDocument()
  })
})
