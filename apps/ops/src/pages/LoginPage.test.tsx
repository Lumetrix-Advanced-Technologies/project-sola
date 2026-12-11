import { beforeEach, describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { fakeCore, problem, renderOps, tokenWith, type Handler } from '../test/alphaHarness'
import { LoginPage } from './LoginPage'

// jsdom has no <dialog> modality
beforeEach(() => {
  const proto = HTMLDialogElement.prototype as unknown as { showModal?: () => void; close?: () => void }
  proto.showModal = function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  }
  proto.close = function (this: HTMLDialogElement) {
    this.removeAttribute('open')
  }
})

const OPERATOR = tokenWith({ pa: true })
const OPERATOR_2FA = tokenWith({ pa: true, mfa: true })
const MERCHANT = tokenWith({ tid: 't1', roles: ['owner'] })
const user = (extra: object = {}) => ({ id: 'u1', email: 'ops@owletly.com', name: 'Ops lead', is_platform_admin: true, created_at: '', last_login_at: null, ...extra })
const session = (token: string, extra: object = {}) => ({ access_token: token, token_type: 'Bearer', expires_at: '', user: user(extra), tenant: null, roles: [], tenants: [] })
const meWith = (operator_mfa_required: boolean): Handler => ({ path }) =>
  path === '/v1/identity/me' ? { body: { user: user(), tenants: [], roles: [], permissions: [], platform_admin: !operator_mfa_required, modules: [], operator_mfa_required } } : undefined

async function signIn(core: ReturnType<typeof fakeCore>, password = 'pw-123456789') {
  const r = renderOps(<LoginPage />, { core, path: '/login', route: '/login' })
  await userEvent.type(screen.getByRole('textbox', { name: /Email/ }), 'ops@owletly.com')
  await userEvent.type(screen.getByLabelText(/^Password/), password)
  await userEvent.click(screen.getByRole('button', { name: 'Sign in' }))
  return r
}

describe('operator sign-in with two-step login (A-13)', () => {
  it('password, then the code from the app; the two-step session opens ops', async () => {
    const core = fakeCore([
      ({ path }) => (path === '/public/v1/identity/auth/login' ? { body: { mfa_required: true, mfa_token: 'owletly_mfa_1', expires_at: '' } } : undefined),
      ({ path }) => (path === '/public/v1/identity/auth/mfa' ? { body: session(OPERATOR_2FA) } : undefined),
      meWith(false),
    ])
    const { auth } = await signIn(core)
    await userEvent.type(await screen.findByRole('textbox', { name: /Code from your authenticator app/ }), '123456')
    await userEvent.click(screen.getByRole('button', { name: 'Verify' }))
    expect(await screen.findByText('ops home')).toBeInTheDocument()
    expect(auth.getToken()).toBe(OPERATOR_2FA)
  })

  it('an operator without two-step login sets it up before ops opens, with the password just typed', async () => {
    const core = fakeCore([
      ({ path }) => (path === '/public/v1/identity/auth/login' ? { body: session(OPERATOR) } : undefined),
      meWith(true),
      ({ path, body }) =>
        path === '/v1/identity/mfa/totp/setup' && (body as { password: string }).password === 'pw-123456789'
          ? { body: { secret: 'JBSWY3DPEHPK3PXP', otpauth_url: 'otpauth://totp/Owletly:ops%40owletly.com?secret=JBSWY3DPEHPK3PXP&issuer=Owletly', issuer: 'Owletly', account: 'ops@owletly.com' } }
          : undefined,
      ({ path }) => (path === '/v1/identity/mfa/totp/enable' ? { body: { recovery_codes: ['k7qd-2m9x', 'p3vz-8hrw'], session: session(OPERATOR_2FA) } } : undefined),
    ])
    const { auth } = await signIn(core)
    expect(await screen.findByRole('heading', { name: 'Set up two-step login' })).toBeInTheDocument()
    expect(await screen.findByRole('img', { name: /QR code for Owletly/ })).toBeInTheDocument()
    expect(auth.getToken()).toBeFalsy() // a password-only operator session never lands in the ops origin
    await userEvent.type(screen.getByRole('textbox', { name: /6-digit code/ }), '654321')
    await userEvent.click(screen.getByRole('button', { name: 'Turn on two-step login' }))
    expect(await screen.findByText('k7qd-2m9x')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('checkbox', { name: /I stored these codes/ }))
    await userEvent.click(screen.getByRole('button', { name: 'Continue' }))
    expect(await screen.findByText('ops home')).toBeInTheDocument()
    expect(auth.getToken()).toBe(OPERATOR_2FA)
    // every set-up call carried the not-yet-stored session
    for (const p of ['/v1/identity/me', '/v1/identity/mfa/totp/setup', '/v1/identity/mfa/totp/enable']) {
      expect(core.calls.find((c) => c.path === p)?.headers.authorization, p).toBe(`Bearer ${OPERATOR}`)
    }
  })

  it('a one-time password: a new password first, then the set-up with it', async () => {
    const core = fakeCore([
      ({ path }) => (path === '/public/v1/identity/auth/login' ? { body: session(OPERATOR, { password_change_required: true }) } : undefined),
      ({ path }) => (path === '/v1/identity/auth/change-password' ? { status: 204, body: null } : undefined),
      meWith(true),
      ({ path }) => (path === '/v1/identity/mfa/totp/setup' ? { body: { secret: 'S', otpauth_url: 'otpauth://totp/x?secret=S', issuer: 'Owletly', account: 'ops@owletly.com' } } : undefined),
    ])
    await signIn(core, 'one-time-123')
    expect(await screen.findByRole('heading', { name: 'Choose your own password' })).toBeInTheDocument()
    await userEvent.type(screen.getByLabelText(/^New password/), 'night watch owl 42')
    await userEvent.type(screen.getByLabelText(/^The same password again/), 'night watch owl 42')
    await userEvent.click(screen.getByRole('button', { name: 'Save and continue' }))
    expect(await screen.findByRole('heading', { name: 'Set up two-step login' })).toBeInTheDocument()
    expect(core.calls.find((c) => c.path === '/v1/identity/auth/change-password')?.body).toEqual({ current_password: 'one-time-123', new_password: 'night watch owl 42' })
    await screen.findByRole('img', { name: /QR code/ })
    expect(core.calls.find((c) => c.path === '/v1/identity/mfa/totp/setup')?.body).toEqual({ password: 'night watch owl 42' })
  })

  it('refuses a merchant account and never stores its token', async () => {
    const core = fakeCore([({ path }) => (path === '/public/v1/identity/auth/login' ? { body: session(MERCHANT) } : undefined)])
    const { auth } = await signIn(core)
    expect(await screen.findByRole('alert')).toHaveTextContent('This account is not a platform admin.')
    expect(auth.getToken()).toBeFalsy()
  })

  it('a wrong code is said plainly; an expired challenge returns to the password', async () => {
    const core = fakeCore([
      ({ path }) => (path === '/public/v1/identity/auth/login' ? { body: { mfa_required: true, mfa_token: 't', expires_at: '' } } : undefined),
      ({ path, body }) => (path === '/public/v1/identity/auth/mfa' ? ((body as { code: string }).code === '111111' ? problem(401, 'invalid_code') : problem(401, 'mfa_challenge_expired')) : undefined),
    ])
    await signIn(core)
    const code = await screen.findByRole('textbox', { name: /Code from your authenticator app/ })
    await userEvent.type(code, '111111')
    await userEvent.click(screen.getByRole('button', { name: 'Verify' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('That code did not work.')
    await userEvent.clear(code)
    await userEvent.type(code, '222222')
    await userEvent.click(screen.getByRole('button', { name: 'Verify' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('took longer than 5 minutes')
    expect(screen.getByRole('button', { name: 'Sign in' })).toBeInTheDocument()
  })
})
