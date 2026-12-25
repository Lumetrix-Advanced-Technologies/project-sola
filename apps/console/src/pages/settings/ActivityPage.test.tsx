import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { fakeApi, me, renderAt } from '../../modules/payments/test/harness'
import { Component as ActivityPage, describeAction } from './ActivityPage'

const ownerMe = ({ path }: { path: string }) => (path === '/v1/identity/me' ? { body: me({ roles: ['owner'], permissions: ['*'], pack: 'BD' }) } : undefined)
const team = ({ path }: { path: string }) =>
  path === '/v1/identity/users'
    ? { body: { data: [{ id: 'u1', user_id: 'u1', email: 'owner@test', name: 'Nusrat Jahan', roles: ['owner'], created_at: '', last_login_at: null, disabled_at: null }], next_cursor: null } }
    : path === '/v1/identity/api-keys'
      ? { body: { data: [{ id: 'k1', name: 'Zapier', prefix: 'owletly_sk_a', roles: ['sales'], scopes: ['read'], created_at: '', last_used_at: null, revoked_at: null }], next_cursor: null } }
      : undefined

const row = (id: string, action: string, actor: Record<string, string>, resource = 'identity.api_key') => ({
  id,
  at: new Date(Date.now() - 60_000).toISOString(),
  actor,
  action,
  resource,
  resource_id: 'r-' + id,
})

describe('Settings → Activity (beta E17)', () => {
  it('lists who did what, pages with Load more and sends the filters as query parameters', async () => {
    const api = fakeApi([
      ownerMe,
      team,
      ({ path, url }) => {
        if (path !== '/v1/identity/audit') return undefined
        const cursor = url.searchParams.get('cursor')
        if (url.searchParams.get('action') === 'books.') return { body: { data: [row('b1', 'books.invoice.posted', { type: 'user', id: 'u1', name: 'Nusrat Jahan' }, 'books.invoice')], next_cursor: null } }
        if (cursor === 'c2') return { body: { data: [row('a3', 'ops.tenant.data_viewed', { type: 'platform_admin', id: '', name: 'Owletly support' }, 'platform.audit_log')], next_cursor: null } }
        return {
          body: {
            data: [row('a1', 'identity.api_key.created', { type: 'api_key', id: 'k1', name: 'Zapier' }), row('a2', 'identity.user.invited', { type: 'user', id: 'u1', name: 'Nusrat Jahan' }, 'identity.user'), row('a3', 'sales.order.confirmed', { type: 'agent', id: 'k9', name: 'pilot@dhaka-threads' }, 'sales.order')],
            next_cursor: 'c2',
          },
        }
      },
    ])
    renderAt(<ActivityPage />, { path: '/settings/activity', client: api.client, roles: ['owner'] })
    const table = await screen.findByRole('table', { name: 'Activity' })
    expect(await within(table).findByText('API key created')).toBeInTheDocument()
    expect(within(table).getByText('User invited')).toBeInTheDocument()
    expect(within(table).getByText('Zapier')).toBeInTheDocument()
    expect(within(table).getByText('Key')).toBeInTheDocument()
    expect(within(table).getByText('Autopilot')).toBeInTheDocument() // the autopilot's agent principal (beta C2)
    // the first read asks for a page of 50 and nothing else
    const first = api.calls.find((c) => c.path.startsWith('/v1/identity/audit'))!
    expect(first.path).toBe('/v1/identity/audit?limit=50')

    await userEvent.click(screen.getByRole('button', { name: 'Load more' }))
    expect(await within(table).findByText('Tenant data viewed')).toBeInTheDocument()
    // the operator is named "Owletly support" (the Who cell; the Area column says the same for ops actions)
    expect(within(table).getAllByText('Owletly support').length).toBeGreaterThan(0)
    expect(within(table).getByText('Support')).toBeInTheDocument()
    expect(api.calls.some((c) => c.path === '/v1/identity/audit?limit=50&cursor=c2')).toBe(true)

    // narrowing by area sends the module prefix, and by who sends the actor id
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Area' }), 'books.')
    expect(await within(table).findByText('Invoice posted')).toBeInTheDocument()
    expect(api.calls.some((c) => c.path === '/v1/identity/audit?limit=50&action=books.')).toBe(true)
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Who' }), 'k1')
    await waitFor(() => expect(api.calls.some((c) => c.path === '/v1/identity/audit?limit=50&actor=k1&action=books.')).toBe(true))
  })

  it('tells a staff member the log is for owners and admins, without asking the API', async () => {
    const api = fakeApi([({ path }) => (path === '/v1/identity/me' ? { body: me({ roles: ['sales'], permissions: ['sales.order.read'], pack: 'BD' }) } : undefined)])
    renderAt(<ActivityPage />, { path: '/settings/activity', client: api.client, roles: ['sales'] })
    expect(await screen.findByText('Only a workspace owner or admin can read the activity log.')).toBeInTheDocument()
    expect(api.calls.some((c) => c.path.startsWith('/v1/identity/audit'))).toBe(false)
  })

  it('reads an admin the same log and shows the refusal when the API says no', async () => {
    const api = fakeApi([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ roles: ['admin'], permissions: ['*'], pack: 'BD' }) } : undefined),
      team,
      ({ path }) => (path === '/v1/identity/audit' ? { status: 403, body: { type: 'urn:owletly:problem:forbidden', title: 'Forbidden', status: 403, code: 'owner_or_admin_required', detail: 'only a workspace owner or admin can read the activity log' } } : undefined),
    ])
    renderAt(<ActivityPage />, { path: '/settings/activity', client: api.client, roles: ['admin'] })
    expect(await screen.findByRole('alert')).toHaveTextContent('only a workspace owner or admin can read the activity log')
  })

  it('names actions in plain words', () => {
    expect(describeAction('identity.api_key.created')).toBe('API key created')
    expect(describeAction('identity.two_step.locked')).toBe('Two-step login locked')
    expect(describeAction('books.invoice.posted')).toBe('Invoice posted')
    expect(describeAction('weird')).toBe('Weird')
  })
})
