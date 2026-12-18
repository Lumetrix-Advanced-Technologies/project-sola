import { beforeEach, describe, expect, it } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes } from 'react-router'
import { OwletlyProvider, createOwletlyQueryClient } from '@owletly/sdk/react'
import { billingKeys, type Subscription } from '@owletly/sdk/modules/billing'
import { ToastProvider } from '@owletly/ui'
import { fakeApi, fakeAuth, type Handler } from '../../payments/test/harness'
import { takeSignOutReason } from '../../../app/signout'
import { BillingBanner } from './BillingBanner'

// BUG-0438: the owner who was signed in when billing suspended the workspace. Every /v1 route of it answers 403
// tenant_suspended (the subscription, /me and switch-tenant too), so after a reload or in a new tab nothing in the session
// knows the pay link. Only a new sign-in tells the owner where to pay: the banner offers it instead of a dead end.

const PAY = 'http://core.test/public/v1/billing/pay/tok'
const refused = { status: 403, body: { type: 'urn:owletly:problem:tenant_suspended', title: 'Forbidden', status: 403, code: 'tenant_suspended', detail: 'tenant is suspended' } }

// every /v1 route of the suspended workspace is refused (tenancy.Check); logout is best effort
const suspendedApi = (extra: Handler[] = []) => fakeApi([...extra, ({ path }) => (path.startsWith('/v1/') ? refused : undefined)])

const known: Subscription = {
  id: 's1',
  plan: 'growth',
  plan_name: 'Owletly suite: Growth',
  status: 'grace',
  rail: 'bkash',
  collection: 'owletly_managed',
  currency: 'BDT',
  amount: { minor: 499000, currency: 'BDT' },
  interval: 'month',
  current_period_start: '2026-11-20T18:00:00Z',
  current_period_end: '2026-12-20T18:00:00Z',
  cancel_at_period_end: false,
  legal_issuer: 'Lumetrix · Owletly team',
  issuer: { name: 'Lumetrix · Owletly team', address: 'Dhaka, Bangladesh', timezone: 'Asia/Dhaka' },
  banner: { state: 'grace', severity: 'critical', message: 'Final notice.', invoice_id: 'inv1', pay_url: PAY },
  entitlements: { plan: 'growth', status: 'active', modules: ['books'], limits: { seats: 5 } },
  notifications: [],
  portal_available: false,
  provider_mode: 'simulator',
}

function setup(opts: { path: string; roles: string[]; api: ReturnType<typeof fakeApi>; cached?: Subscription }) {
  const auth = fakeAuth(opts.roles)
  const qc = createOwletlyQueryClient()
  // what the session read before the suspension (stale, so the banner reads it again and is refused)
  if (opts.cached) qc.setQueryData(billingKeys.subscription(), opts.cached, { updatedAt: 1 })
  render(
    <MemoryRouter initialEntries={[opts.path]}>
      <OwletlyProvider client={opts.api.client} auth={auth} queryClient={qc}>
        <ToastProvider>
          <Routes>
            <Route path="/login" element={<p>sign-in page</p>} />
            <Route path="*" element={<BillingBanner />} />
          </Routes>
        </ToastProvider>
      </OwletlyProvider>
    </MemoryRouter>,
  )
  return { auth }
}

beforeEach(() => window.sessionStorage.clear())

describe('<BillingBanner> in a workspace suspended during the session (BUG-0438)', () => {
  it('the owner signs in again to pay: the session ends and the sign-in page says why', async () => {
    const user = userEvent.setup()
    const api = suspendedApi()
    const { auth } = setup({ path: '/sales', roles: ['owner'], api })
    const banner = await screen.findByRole('alert')
    expect(banner).toHaveTextContent('This workspace is suspended for non-payment.')
    expect(banner).toHaveTextContent('Sign in again to get the link to pay it.')
    expect(within(banner).queryByRole('link', { name: 'Pay now' })).toBeNull()
    expect(within(banner).queryByRole('link', { name: 'Plan & billing' })).toBeNull() // refused as well

    await user.click(within(banner).getByRole('button', { name: 'Sign in again to pay' }))
    expect(await screen.findByText('sign-in page')).toBeInTheDocument()
    expect(auth.getToken()).toBeFalsy() // else the sign-in page would send the person straight back
    expect(takeSignOutReason()).toBe('tenant_suspended')
    expect(api.calls.some((c) => c.method === 'POST' && c.path === '/v1/identity/auth/logout')).toBe(true)
  })

  it('shows on the billing pages too, whose every read is refused', async () => {
    setup({ path: '/billing/invoices', roles: ['owner'], api: suspendedApi() })
    expect(await screen.findByRole('button', { name: 'Sign in again to pay' })).toBeInTheDocument()
  })

  it('an admin or accountant is told to ask the owner, with no sign-in action of their own', async () => {
    const api = suspendedApi()
    setup({ path: '/', roles: ['accountant'], api })
    const banner = await screen.findByRole('alert')
    expect(banner).toHaveTextContent('Ask the workspace owner to pay it: signing in again shows them the link.')
    expect(within(banner).queryByRole('button', { name: /Sign in again/ })).toBeNull()
  })

  it('a pay link the session already knew is kept: Pay now, no sign-in needed', async () => {
    const api = suspendedApi()
    setup({ path: '/sales', roles: ['owner'], api, cached: known })
    await waitFor(() => expect(api.calls.some((c) => c.path === '/v1/billing/subscription')).toBe(true))
    const banner = await screen.findByRole('alert')
    await waitFor(() => expect(banner).toHaveTextContent('This workspace is suspended for non-payment.'))
    expect(within(banner).getByRole('link', { name: 'Pay now' })).toHaveAttribute('href', PAY)
    expect(within(banner).queryByRole('button', { name: /Sign in again/ })).toBeNull()
  })

  it('stays away from roles that cannot see billing', async () => {
    const api = suspendedApi()
    setup({ path: '/', roles: ['agent'], api })
    await waitFor(() => expect(api.calls.some((c) => c.path === '/v1/identity/me')).toBe(true))
    await new Promise((r) => setTimeout(r, 20))
    expect(screen.queryByRole('alert')).toBeNull()
    expect(api.calls.some((c) => c.path === '/v1/billing/subscription')).toBe(false)
  })
})
