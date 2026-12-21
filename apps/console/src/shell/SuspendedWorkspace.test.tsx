import { beforeEach, describe, expect, it } from 'vitest'
import { cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes } from 'react-router'
import { OwletlyProvider, createOwletlyQueryClient } from '@owletly/sdk/react'
import { ToastProvider } from '@owletly/ui'
import { fakeApi, fakeAuth, me, renderAt, type Handler } from '../modules/payments/test/harness'
import { takeSignOutReason } from '../app/signout'
import { SuspendedWorkspacesBanner } from './SuspendedWorkspace'
import { TenantSwitcher } from './TenantSwitcher'

// BUG-0438: an owner who also has an active workspace signs in to that one, and no session reaches their suspended
// workspace. GET /me lists it apart (`suspended_workspaces`); the switcher and a shell notice offer it, and the switch to
// it is refused with where to pay, which the console shows instead of an error.

const PAY = 'https://api.owletly.test/public/v1/billing/pay/tok123'
const shop = { id: 't-shop', slug: 'shop', name: 'Shop Two', roles: ['owner'] }
const current = { id: 't1', slug: 'shop', name: 'Dhaka Threads Ltd.', roles: ['owner'] }

const suspended = (extra: object = {}) => ({
  status: 403,
  body: { type: 'urn:owletly:problem:tenant_suspended', title: 'Forbidden', status: 403, code: 'tenant_suspended', detail: 'workspace Shop Two is suspended', workspace: 'shop', ...extra },
})

function api(refusal: { status: number; body: object }, suspendedWorkspaces: object[] = [shop]) {
  const handlers: Handler[] = [
    ({ path }) =>
      path === '/v1/identity/me'
        ? { body: { ...me({ roles: ['owner'], permissions: [], pack: 'BD' }), tenants: [current], suspended_workspaces: suspendedWorkspaces } }
        : undefined,
    ({ path, method }) => (path === '/v1/identity/auth/switch-tenant' && method === 'POST' ? refusal : undefined),
  ]
  return fakeApi(handlers)
}

beforeEach(() => window.sessionStorage.clear())

describe('<TenantSwitcher> with a suspended workspace (BUG-0438)', () => {
  it('lists it apart; choosing it shows what is unpaid and the pay link, not an error', async () => {
    const user = userEvent.setup()
    const core = api(suspended({ pay_url: PAY, pay_via: 'pay_link', invoice_number: 'OWL-BD-2026-000042', amount: { minor: 499000, currency: 'BDT' } }))
    renderAt(<TenantSwitcher />, { path: '/', client: core.client, roles: ['owner'] })
    await user.click(await screen.findByRole('button', { name: /Switch workspace/ }))
    const menu = screen.getByRole('menu')
    expect(within(menu).getByText('Suspended')).toBeInTheDocument()
    await user.click(within(menu).getByRole('menuitem', { name: /Shop Two/ }))

    const dialog = await screen.findByRole('dialog', { name: 'Shop Two is suspended' })
    expect(dialog).toHaveTextContent('Owletly invoice OWL-BD-2026-000042')
    expect(dialog).toHaveTextContent('is unpaid. Paying it reactivates the workspace at once; then choose it again under Workspaces.')
    expect(within(dialog).getByRole('link', { name: 'Pay the invoice' })).toHaveAttribute('href', PAY)
    expect(core.calls.find((c) => c.path === '/v1/identity/auth/switch-tenant')?.body).toEqual({ tenant_id: 't-shop' })
    expect(screen.queryByText('Could not switch workspace')).toBeNull()
  })

  it('an Owletly team suspension points to support', async () => {
    const user = userEvent.setup()
    renderAt(<TenantSwitcher />, { path: '/', client: api(suspended()).client, roles: ['owner'] })
    await user.click(await screen.findByRole('button', { name: /Switch workspace/ }))
    await user.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: /Shop Two/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Shop Two is suspended' })
    expect(within(dialog).queryByRole('link', { name: /Pay|Update|Confirm/ })).toBeNull()
    expect(within(dialog).getByRole('link', { name: 'support@owletly.com' })).toHaveAttribute('href', expect.stringMatching(/^mailto:support@owletly\.com/))
  })

  it('any other refusal is still an error', async () => {
    const user = userEvent.setup()
    const core = api({ status: 403, body: { type: 'urn:owletly:problem:not_a_member', title: 'Forbidden', status: 403, code: 'not_a_member', detail: 'you are not a member of that workspace' } })
    renderAt(<TenantSwitcher />, { path: '/', client: core.client, roles: ['owner'] })
    await user.click(await screen.findByRole('button', { name: /Switch workspace/ }))
    await user.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: /Shop Two/ }))
    expect(await screen.findByText('Could not switch workspace')).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('no Suspended group when the person owns none', async () => {
    const user = userEvent.setup()
    renderAt(<TenantSwitcher />, { path: '/', client: api(suspended(), []).client, roles: ['owner'] })
    await user.click(await screen.findByRole('button', { name: /Switch workspace/ }))
    expect(within(screen.getByRole('menu')).queryByText('Suspended')).toBeNull()
  })
})

describe('<SuspendedWorkspacesBanner> (BUG-0438)', () => {
  it('names the suspended workspace and shows how to reactivate it; dismissed for the browser session', async () => {
    const user = userEvent.setup()
    const core = api(suspended({ pay_url: 'https://billing.stripe.test/p/session/x', pay_via: 'card_portal' }))
    renderAt(<SuspendedWorkspacesBanner />, { path: '/', client: core.client, roles: ['owner'] })
    const notice = await screen.findByRole('status')
    expect(notice).toHaveTextContent('Your workspace Shop Two is suspended.')
    await user.click(within(notice).getByRole('button', { name: 'How to reactivate it' }))
    const dialog = await screen.findByRole('dialog', { name: 'Shop Two is suspended' })
    expect(dialog).toHaveTextContent('Your Owletly invoice is unpaid.')
    expect(within(dialog).getByRole('link', { name: 'Update your card' })).toHaveAttribute('href', 'https://billing.stripe.test/p/session/x')
    await user.click(within(dialog).getByRole('button', { name: 'Close' }))

    await user.click(within(screen.getByRole('status')).getByRole('button', { name: 'Dismiss' }))
    await waitFor(() => expect(screen.queryByRole('status')).toBeNull())
    cleanup()
    const again = api(suspended())
    renderAt(<SuspendedWorkspacesBanner />, { path: '/', client: again.client, roles: ['owner'] })
    await waitFor(() => expect(again.calls.some((c) => c.path === '/v1/identity/me')).toBe(true))
    await new Promise((r) => setTimeout(r, 20))
    expect(screen.queryByRole('status')).toBeNull()
  })

  it('shows nothing when the person owns no suspended workspace', async () => {
    const core = api(suspended(), [])
    renderAt(<SuspendedWorkspacesBanner />, { path: '/', client: core.client, roles: ['owner'] })
    await waitFor(() => expect(core.calls.some((c) => c.path === '/v1/identity/me')).toBe(true))
    await new Promise((r) => setTimeout(r, 20))
    expect(screen.queryByRole('status')).toBeNull()
  })
})

describe('<TenantSwitcher> when this session’s own workspace was suspended (BUG-0438)', () => {
  // every /v1 route of it answers 403 tenant_suspended, /me and switch-tenant included
  const refused = suspended()
  function setup(handlers: Handler[]) {
    const core = fakeApi(handlers)
    const auth = fakeAuth(['owner'])
    render(
      <MemoryRouter initialEntries={['/']}>
        <OwletlyProvider client={core.client} auth={auth} queryClient={createOwletlyQueryClient()}>
          <ToastProvider>
            <Routes>
              <Route path="/login" element={<p>sign-in page</p>} />
              <Route path="*" element={<TenantSwitcher />} />
            </Routes>
          </ToastProvider>
        </OwletlyProvider>
      </MemoryRouter>,
    )
    return { core, auth }
  }

  it('offers a new sign-in instead of “Workspaces unavailable”, which ends this session', async () => {
    const user = userEvent.setup()
    const { core, auth } = setup([({ path }) => (path.startsWith('/v1/') ? refused : undefined)])
    await user.click(await screen.findByRole('button', { name: /Switch workspace/ }))
    const menu = screen.getByRole('menu')
    expect(within(menu).queryByText('Workspaces unavailable right now')).toBeNull()
    await user.click(within(menu).getByRole('menuitem', { name: /Sign in again/ }))
    expect(await screen.findByText('sign-in page')).toBeInTheDocument()
    expect(auth.getToken()).toBeFalsy()
    expect(takeSignOutReason()).toBe('tenant_suspended')
    expect(core.calls.some((c) => c.path === '/v1/identity/auth/switch-tenant')).toBe(false)
  })

  it('with a workspace list cached from before, a switch refused by the guard offers a new sign-in, not “write to support”', async () => {
    const user = userEvent.setup()
    const other = { id: 't2', slug: 'harbour', name: 'Harbour Goods', roles: ['admin'] }
    const { auth } = setup([
      ({ path }) => (path === '/v1/identity/me' ? { body: { ...me({ roles: ['owner'], permissions: ['*'], pack: 'BD' }), tenants: [current, other] } } : undefined),
      // the platform guard's refusal of this session's suspended workspace names no workspace (identity's always does)
      ({ path }) => (path === '/v1/identity/auth/switch-tenant' ? { status: 403, body: { type: 'urn:owletly:problem:tenant_suspended', title: 'Forbidden', status: 403, code: 'tenant_suspended', detail: 'tenant is suspended' } } : undefined),
    ])
    await user.click(await screen.findByRole('button', { name: /Switch workspace/ }))
    await user.click(within(screen.getByRole('menu')).getByRole('menuitemradio', { name: /Harbour Goods/ }))
    const dialog = await screen.findByRole('dialog', { name: 'This workspace is suspended' })
    expect(dialog).toHaveTextContent('It was suspended while you were signed in, so this session cannot open another workspace.')
    expect(screen.queryByRole('dialog', { name: 'Harbour Goods is suspended' })).toBeNull()
    expect(within(dialog).queryByRole('link', { name: 'support@owletly.com' })).toBeNull()
    await user.click(within(dialog).getByRole('button', { name: 'Sign in again' }))
    expect(await screen.findByText('sign-in page')).toBeInTheDocument()
    expect(auth.getToken()).toBeFalsy()
    expect(takeSignOutReason()).toBe('tenant_suspended')
  })

  // BUG-0988: a platform admin who is a member (not the owner) of a workspace suspended since the list was cached is
  // refused by identity, which names the chosen workspace: that one is suspended, this session's is fine
  it('a switch refused by identity naming the chosen workspace says that one is suspended, not this session’s', async () => {
    const user = userEvent.setup()
    const other = { id: 't2', slug: 'harbour', name: 'Harbour Goods', roles: ['sales'] }
    const { auth } = setup([
      ({ path }) => (path === '/v1/identity/me' ? { body: { ...me({ roles: ['admin'], permissions: ['*'], pack: 'BD' }), tenants: [current, other] } } : undefined),
      ({ path }) =>
        path === '/v1/identity/auth/switch-tenant'
          ? { status: 403, body: { type: 'urn:owletly:problem:tenant_suspended', title: 'Forbidden', status: 403, code: 'tenant_suspended', detail: 'workspace is suspended', workspace: 'harbour' } }
          : undefined,
    ])
    await user.click(await screen.findByRole('button', { name: /Switch workspace/ }))
    await user.click(within(screen.getByRole('menu')).getByRole('menuitemradio', { name: /Harbour Goods/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Harbour Goods is suspended' })
    expect(within(dialog).getByRole('link', { name: 'support@owletly.com' })).toBeInTheDocument()
    expect(screen.queryByRole('dialog', { name: 'This workspace is suspended' })).toBeNull()
    expect(auth.getToken()).toBeTruthy()
  })

  it('any other failure of /me stays “Workspaces unavailable right now”', async () => {
    const user = userEvent.setup()
    setup([]) // /me answers 404
    await user.click(await screen.findByRole('button', { name: /Switch workspace/ }))
    const menu = screen.getByRole('menu')
    expect(within(menu).getByText('Workspaces unavailable right now')).toBeInTheDocument()
    expect(within(menu).queryByRole('menuitem', { name: /Sign in again/ })).toBeNull()
  })
})
