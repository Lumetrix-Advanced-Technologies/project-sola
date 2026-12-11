import { afterEach, describe, expect, it, vi } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ConsentRequest } from '@owletly/sdk'
import { fakeApi, renderAt } from '../modules/payments/test/harness'
import { Component as Consent } from './OAuthConsent'

const request = (over: Partial<ConsentRequest> = {}): ConsentRequest => ({
  id: 'req1',
  client: { client_id: 'c1', name: 'Claude', kind: 'dynamic' },
  redirect_host: 'claude.ai',
  local_redirect: false,
  scopes: [
    { scope: 'mcp:read', title: 'Look up your shop', description: 'Orders, stock, payouts and the inbox.', requested: true },
    { scope: 'mcp:write', title: 'Act for you', description: 'Adjust stock, create orders, reply to customers.', requested: true },
  ],
  workspace: { id: 't1', slug: 'shop', name: 'Dhaka Threads Ltd.', roles: ['owner'] },
  default_role: 'sales',
  roles: [
    { role: 'admin', description: 'Everything except owner-only actions.' },
    { role: 'sales', description: 'Customers, orders and the inbox.' },
    { role: 'viewer', description: 'Looks at everything, changes nothing.' },
  ],
  resource: 'http://core.test/mcp',
  expires_at: '2026-12-07T08:10:00Z',
  notes: ['Orders above Tk 20,000 wait for you to confirm.'],
  ...over,
})

const loc = window.location
afterEach(() => Object.defineProperty(window, 'location', { configurable: true, value: loc }))

describe('AI-assistant consent screen (P2q)', () => {
  it('shows who asks, where it returns and the workspace; a look-only grant suggests Viewer; Allow sends the choice and returns', async () => {
    const user = userEvent.setup()
    const assign = vi.fn()
    Object.defineProperty(window, 'location', { configurable: true, value: { ...loc, assign } })
    const { client, calls } = fakeApi([
      ({ path, method }) => (path === '/v1/identity/oauth/requests/req1' && method === 'GET' ? { body: request() } : undefined),
      ({ path, method }) =>
        path === '/v1/identity/oauth/requests/req1' && method === 'POST' ? { body: { redirect_to: 'https://claude.ai/api/mcp/auth_callback?code=abc&state=s' } } : undefined,
    ])
    renderAt(<Consent />, { path: '/oauth/consent?request=req1', client, roles: ['owner'] })
    expect(await screen.findByRole('heading', { name: 'Claude wants to work in your Owletly workspace' })).toBeInTheDocument()
    expect(screen.getByText(/Owletly cannot check who made this assistant/)).toBeInTheDocument()
    expect(screen.getByText('claude.ai')).toBeInTheDocument()
    expect(screen.getByText('Dhaka Threads Ltd.')).toBeInTheDocument()
    expect(screen.getByText('Orders above Tk 20,000 wait for you to confirm.')).toBeInTheDocument()
    const role = screen.getByRole('combobox', { name: 'Acts as' })
    expect(role).toHaveValue('sales')
    expect(screen.queryByRole('option', { name: 'Owner' })).toBeNull()
    await user.click(screen.getByRole('checkbox', { name: /Act for you/ }))
    expect(role).toHaveValue('viewer')
    await user.click(screen.getByRole('button', { name: 'Allow Claude' }))
    await waitFor(() => expect(assign).toHaveBeenCalledWith('https://claude.ai/api/mcp/auth_callback?code=abc&state=s'))
    expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ approve: true, scopes: ['mcp:read'], role: 'viewer' })
  })

  it('warns about a return to this computer, and Deny sends no scopes', async () => {
    const user = userEvent.setup()
    const assign = vi.fn()
    Object.defineProperty(window, 'location', { configurable: true, value: { ...loc, assign } })
    const { client, calls } = fakeApi([
      ({ path, method }) =>
        path === '/v1/identity/oauth/requests/req1' && method === 'GET'
          ? {
              body: request({
                local_redirect: true,
                redirect_host: 'localhost:6274',
                client: { client_id: 'https://x.dev/c.json', name: 'Inspector', kind: 'metadata_document', domain: 'x.dev' },
                notes: [
                  'This assistant runs on a computer (it returns to localhost:6274). Approve only if you started the connection yourself, on this computer.',
                  'You can disconnect the assistant at any time under Developer → API keys.',
                  'Orders above Tk 20,000 wait for you to confirm.',
                ],
              }),
            }
          : undefined,
      ({ path, method }) => (path === '/v1/identity/oauth/requests/req1' && method === 'POST' ? { body: { redirect_to: 'http://localhost:6274/cb?error=access_denied' } } : undefined),
    ])
    renderAt(<Consent />, { path: '/oauth/consent?request=req1', client, roles: ['owner'] })
    expect(await screen.findByText(/That is an app on this computer/)).toBeInTheDocument()
    expect(screen.getByText('Identified by x.dev.')).toBeInTheDocument()
    // the server's notes the screen already says are not repeated; the others are shown
    expect(screen.queryByText(/This assistant runs on a computer/)).toBeNull()
    expect(screen.queryByText(/You can disconnect the assistant at any time/)).toBeNull()
    expect(screen.getByText('Orders above Tk 20,000 wait for you to confirm.')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Deny' }))
    await waitFor(() => expect(assign).toHaveBeenCalledWith('http://localhost:6274/cb?error=access_denied'))
    expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ approve: false })
  })

  it('an expired request and a role that cannot connect assistants say what to do', async () => {
    const expired = fakeApi([
      ({ path }) => (path === '/v1/identity/oauth/requests/old' ? { status: 404, body: { type: 'x', title: 'Not found', status: 404, code: 'oauth_request_expired' } } : undefined),
    ])
    const { unmount } = renderAt(<Consent />, { path: '/oauth/consent?request=old', client: expired.client, roles: ['owner'] })
    expect(await screen.findByText('This request has expired')).toBeInTheDocument()
    unmount()
    const denied = fakeApi([
      ({ path }) => (path === '/v1/identity/oauth/requests/req1' ? { status: 403, body: { type: 'x', title: 'Forbidden', status: 403, code: 'permission_denied' } } : undefined),
    ])
    renderAt(<Consent />, { path: '/oauth/consent?request=req1', client: denied.client, roles: ['sales'] })
    expect(await screen.findByText('Only the owner or an admin can connect an assistant')).toBeInTheDocument()
  })
})
