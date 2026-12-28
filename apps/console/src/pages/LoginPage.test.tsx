import { beforeEach, describe, expect, it } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes } from 'react-router'
import { createAuthStore } from '@owletly/sdk'
import { OwletlyProvider, createOwletlyQueryClient } from '@owletly/sdk/react'
import { ToastProvider } from '@owletly/ui'
import { fakeApi, type Handler } from '../test/harness'
import { setSignOutReason } from '../app/signout'
import { siteOrigin, testerAgreementUrl } from '../app/alpha'
import { LoginPage } from './LoginPage'

const b64 = (o: unknown) => btoa(JSON.stringify(o)).replace(/=+$/, '').replace(/\+/g, '-').replace(/\//g, '_')
const TOKEN = `${b64({ alg: 'none' })}.${b64({ sub: 'u1', tid: 't1', roles: ['owner'], exp: Math.floor(Date.now() / 1000) + 3600 })}.sig`
const user = (extra: object = {}) => ({ id: 'u1', email: 'mina@shop.test', name: 'Mina', is_platform_admin: false, created_at: '', last_login_at: null, ...extra })
const sessionBody = (extra: object = {}) => ({ access_token: TOKEN, token_type: 'Bearer', expires_at: '', user: user(extra), tenant: null, roles: ['owner'], tenants: [] })
const problem = (status: number, code: string, detail = code) => ({ status, body: { type: `urn:Owletly:problem:${code}`, title: 'x', status, code, detail } })

function setup(handlers: Handler[]) {
  const api = fakeApi(handlers)
  const auth = createAuthStore({ persist: false })
  render(
    <MemoryRouter initialEntries={['/login']}>
      <OwletlyProvider client={api.client} auth={auth} queryClient={createOwletlyQueryClient()}>
        <ToastProvider>
          <Routes>
            <Route path="/login" element={<LoginPage />} />
            <Route path="/verify" element={<p>verify page</p>} />
            <Route path="*" element={<p>console home</p>} />
          </Routes>
        </ToastProvider>
      </OwletlyProvider>
    </MemoryRouter>,
  )
  return { api, auth }
}

async function signIn(email = 'mina@shop.test', password = 'one-time-pw-1') {
  await userEvent.type(screen.getByRole('textbox', { name: /Work email/ }), email)
  await userEvent.type(screen.getByLabelText(/^Password/), password)
  await userEvent.click(screen.getByRole('button', { name: 'Sign in' }))
}

beforeEach(() => window.sessionStorage.clear())

describe('console sign-in during the alpha (A-14)', () => {
  it('says up front that the alpha is invite-only and links the tester agreement', () => {
    setup([])
    expect(screen.getByRole('note')).toHaveTextContent('Owletly is in a private alpha. Only invited testers can sign in')
    expect(screen.getByRole('link', { name: 'tester agreement' })).toHaveAttribute('href', 'https://owletly.com/legal/alpha-tester-agreement/')
  })

  it('tells someone who is not on the testers’ list that the alpha is invite-only', async () => {
    const { auth } = setup([({ path }) => (path === '/public/v1/identity/auth/login' ? problem(403, 'access_not_allowlisted', 'not on the alpha access list') : undefined)])
    await signIn('stranger@shop.test')
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('This alpha is invite-only')
    expect(alert).toHaveTextContent('stranger@shop.test is not on the list of testers')
    expect(screen.getByRole('link', { name: 'support@owletly.com' })).toHaveAttribute('href', expect.stringMatching(/^mailto:support@owletly\.com\?subject=/))
    expect(auth.getToken()).toBeFalsy()
  })

  it('explains a sign-out caused by leaving the access list', () => {
    setSignOutReason('access_not_allowlisted')
    setup([])
    expect(screen.getByRole('alert')).toHaveTextContent('Your access to the Owletly alpha has ended or is paused')
  })

  it('a wrong password stays a plain mismatch', async () => {
    setup([({ path }) => (path === '/public/v1/identity/auth/login' ? problem(401, 'invalid_credentials') : undefined)])
    await signIn()
    expect(await screen.findByRole('alert')).toHaveTextContent('That email and password do not match.')
  })

  it('a locked account says how long the pause is and points to the password reset (beta E6)', async () => {
    const locked = { status: 429, body: { ...problem(429, 'account_locked').body, retry_after: 1795, locked_until: '2026-12-23T10:30:00Z' } }
    setup([({ path }) => (path === '/public/v1/identity/auth/login' ? locked : undefined)])
    await signIn()
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Too many wrong passwords: sign-in to this account is paused for 30 minutes.')
    expect(alert).toHaveTextContent('Reset your password')
  })
})

describe('two-step login and the one-time password', () => {
  it('asks for the code from the app, then signs in', async () => {
    const { api, auth } = setup([
      ({ path }) =>
        path === '/public/v1/identity/auth/login' ? { body: { mfa_required: true, mfa_token: 'owletly_mfa_abc', mfa_methods: ['totp', 'recovery_code'], expires_at: '' } } : undefined,
      ({ path, body }) => (path === '/public/v1/identity/auth/mfa' ? ((body as { code?: string }).code === '123456' ? { body: sessionBody() } : problem(401, 'invalid_code')) : undefined),
    ])
    await signIn()
    expect(await screen.findByRole('heading', { name: 'Two-step login' })).toBeInTheDocument()
    expect(auth.getToken()).toBeFalsy()
    const code = screen.getByRole('textbox', { name: /Code from your authenticator app/ })
    await userEvent.type(code, '000000')
    await userEvent.click(screen.getByRole('button', { name: 'Verify' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('That code did not work.')
    await userEvent.clear(code)
    await userEvent.type(code, '123 456')
    await userEvent.click(screen.getByRole('button', { name: 'Verify' }))
    expect(await screen.findByText('console home')).toBeInTheDocument()
    expect(auth.getToken()).toBe(TOKEN)
    expect(api.calls.filter((c) => c.path === '/public/v1/identity/auth/mfa').map((c) => c.body)).toEqual([
      { mfa_token: 'owletly_mfa_abc', code: '000000' },
      { mfa_token: 'owletly_mfa_abc', code: '123456' },
    ])
  })

  it('an expired challenge goes back to the password', async () => {
    setup([
      ({ path }) => (path === '/public/v1/identity/auth/login' ? { body: { mfa_required: true, mfa_token: 't', expires_at: '' } } : undefined),
      ({ path }) => (path === '/public/v1/identity/auth/mfa' ? problem(401, 'mfa_challenge_expired') : undefined),
    ])
    await signIn()
    await userEvent.type(await screen.findByRole('textbox', { name: /Code from your authenticator app/ }), '123456')
    await userEvent.click(screen.getByRole('button', { name: 'Verify' }))
    expect(await screen.findByText(/took longer than 5 minutes/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Sign in' })).toBeInTheDocument()
  })

  it('a one-time password from the Owletly team must be replaced before the console opens (A-27)', async () => {
    const { api, auth } = setup([
      ({ path }) => (path === '/public/v1/identity/auth/login' ? { body: sessionBody({ password_change_required: true }) } : undefined),
      ({ path, method }) => (path === '/v1/identity/auth/change-password' && method === 'POST' ? { status: 204, body: null } : undefined),
    ])
    await signIn('mina@shop.test', 'one-time-pw-1')
    expect(await screen.findByRole('heading', { name: 'Choose your own password' })).toBeInTheDocument()
    expect(auth.getToken()).toBeFalsy() // not in the console yet
    await userEvent.type(screen.getByLabelText(/^New password/), 'a quiet owl at dawn')
    await userEvent.type(screen.getByLabelText(/^The same password again/), 'a quiet owl at dusk')
    expect(screen.getByText('The two passwords are not the same.')).toBeInTheDocument()
    await userEvent.clear(screen.getByLabelText(/^The same password again/))
    await userEvent.type(screen.getByLabelText(/^The same password again/), 'a quiet owl at dawn')
    await userEvent.click(screen.getByRole('button', { name: 'Save and continue' }))
    expect(await screen.findByText('console home')).toBeInTheDocument()
    const call = api.calls.find((c) => c.path === '/v1/identity/auth/change-password')!
    expect(call.body).toEqual({ current_password: 'one-time-pw-1', new_password: 'a quiet owl at dawn' })
    expect(call.headers.authorization).toBe(`Bearer ${TOKEN}`)
    expect(auth.getToken()).toBe(TOKEN)
  })
})

describe('the public site next to the console', () => {
  it('is the configured site URL, else owletly.com; never guessed from the host name (hosting-topology.md WEB-8)', () => {
    expect(siteOrigin('https://owletly.test:18443')).toBe('https://owletly.test:18443')
    expect(siteOrigin('https://example.com/')).toBe('https://example.com')
    expect(siteOrigin('')).toBe('https://owletly.com')
    // the test build names no site (VITE_OWLETLY_SITE_URL unset, no owletly-config.json in tests)
    expect(siteOrigin()).toBe('https://owletly.com')
    expect(testerAgreementUrl('https://example.com')).toBe('https://example.com/legal/alpha-tester-agreement/')
    expect(testerAgreementUrl()).toBe('https://owletly.com/legal/alpha-tester-agreement/')
  })
})

describe('waits for every step', () => {
  it('never stores a session before the last step', async () => {
    const { auth } = setup([({ path }) => (path === '/public/v1/identity/auth/login' ? { body: sessionBody({ password_change_required: true }) } : undefined)])
    await signIn()
    await waitFor(() => expect(screen.getByRole('heading', { name: 'Choose your own password' })).toBeInTheDocument())
    expect(auth.getToken()).toBeFalsy()
  })
})

describe('a suspended workspace (BUG-0438)', () => {
  const suspended = (extra: object = {}) => ({
    status: 403,
    body: { type: 'urn:owletly:problem:tenant_suspended', title: 'Forbidden', status: 403, code: 'tenant_suspended', detail: 'workspace Dhaka Threads is suspended', workspace: 'dhaka-threads', ...extra },
  })
  const PAY = 'https://api.owletly.test/public/v1/billing/pay/tok123'

  it('the owner is told what is unpaid and gets the pay link, not a session', async () => {
    const { auth } = setup([
      ({ path }) =>
        path === '/public/v1/identity/auth/login'
          ? suspended({ pay_url: PAY, pay_via: 'pay_link', invoice_number: 'OWL-BD-2026-000042', amount: { minor: 499000, currency: 'BDT' } })
          : undefined,
    ])
    await signIn('owner@shop.test', 'right-password-1')
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('This workspace is suspended')
    expect(alert).toHaveTextContent('Owletly invoice OWL-BD-2026-000042')
    expect(alert).toHaveTextContent('is unpaid. Paying it reactivates the workspace at once')
    expect(within(alert).getByRole('link', { name: 'Pay the invoice' })).toHaveAttribute('href', PAY)
    expect(screen.getAllByRole('alert')).toHaveLength(1) // no second, generic error
    expect(auth.getToken()).toBeFalsy()
  })

  it('a failed card renewal sends the owner to update the card', async () => {
    setup([({ path }) => (path === '/public/v1/identity/auth/login' ? suspended({ pay_url: 'https://billing.stripe.test/p/session/x', pay_via: 'card_portal' }) : undefined)])
    await signIn('owner@shop.test', 'right-password-1')
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Your Owletly invoice is unpaid.')
    expect(within(alert).getByRole('link', { name: 'Update your card' })).toHaveAttribute('href', 'https://billing.stripe.test/p/session/x')
  })

  it('a suspension by the Owletly team points to support (no pay link)', async () => {
    setup([({ path }) => (path === '/public/v1/identity/auth/login' ? suspended() : undefined)])
    await signIn('owner@shop.test', 'right-password-1')
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('to find out why and how to reactivate it.')
    expect(within(alert).queryByRole('link', { name: /Pay|Update|Confirm/ })).toBeNull()
    expect(within(alert).getByRole('link', { name: 'support@owletly.com' })).toHaveAttribute('href', expect.stringMatching(/^mailto:support@owletly\.com/))
  })

  it('says why after "Sign in again to pay" ended a session in the suspended workspace; the refusal then takes over', async () => {
    setSignOutReason('tenant_suspended')
    setup([({ path }) => (path === '/public/v1/identity/auth/login' ? suspended({ pay_url: PAY, pay_via: 'pay_link' }) : undefined)])
    expect(screen.getByText(/Your workspace is suspended, so you were signed out\. Sign in again: if you own it, you will see how to pay/)).toBeInTheDocument()
    expect(screen.queryByText(/Your access to the Owletly alpha has ended/)).toBeNull()
    await signIn('owner@shop.test', 'right-password-1')
    expect(within(await screen.findByRole('alert')).getByRole('link', { name: 'Pay the invoice' })).toHaveAttribute('href', PAY)
    expect(screen.queryByText(/so you were signed out/)).toBeNull()
  })

  it('after the two-step code, the refusal comes back to the sign-in with the link', async () => {
    const { auth } = setup([
      ({ path }) => (path === '/public/v1/identity/auth/login' ? { body: { mfa_required: true, mfa_token: 't', expires_at: '' } } : undefined),
      ({ path }) => (path === '/public/v1/identity/auth/mfa' ? suspended({ pay_url: PAY, pay_via: 'confirm_card' }) : undefined),
    ])
    await signIn('owner@shop.test', 'right-password-1')
    await userEvent.type(await screen.findByRole('textbox', { name: /Code from your authenticator app/ }), '123456')
    await userEvent.click(screen.getByRole('button', { name: 'Verify' }))
    const alert = await screen.findByRole('alert')
    expect(within(alert).getByRole('link', { name: 'Confirm the card payment' })).toHaveAttribute('href', PAY)
    expect(screen.getByRole('button', { name: 'Sign in' })).toBeInTheDocument()
    expect(screen.queryByText(/took longer than 5 minutes/)).toBeNull()
    expect(auth.getToken()).toBeFalsy()
  })
})

// Beta E1 and E2: the way to a new password, and an owner whose address is not confirmed yet is sent to the inbox screen.
describe('password reset and email verification from the sign-in page', () => {
  it('links the forgot-password page and the sign-up page', () => {
    setup([])
    expect(screen.getByRole('link', { name: 'Forgot your password?' })).toHaveAttribute('href', '/forgot')
    expect(screen.getByRole('link', { name: 'Create your workspace' })).toHaveAttribute('href', '/signup') // beta E3
  })

  it('sends an unconfirmed owner to check the inbox instead of a bare refusal', async () => {
    const { auth } = setup([({ path }) => (path === '/public/v1/identity/auth/login' ? problem(403, 'email_unverified', 'confirm your email address first') : undefined)])
    await signIn('nasrin@khulna-crafts.test')
    expect(await screen.findByText('verify page')).toBeInTheDocument()
    expect(auth.getToken()).toBeFalsy()
  })
})
