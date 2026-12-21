import { beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { fakeApi, renderAt } from '../../modules/payments/test/harness'
import { TwoStepCard } from './TwoStepCard'

beforeEach(() => {
  const proto = HTMLDialogElement.prototype as unknown as { showModal?: () => void; close?: () => void }
  proto.showModal = function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  }
  proto.close = function (this: HTMLDialogElement) {
    this.removeAttribute('open')
  }
})

const status = (on: boolean, left = 10) => ({ two_step_enabled: on, enabled_at: on ? '2026-12-07T10:00:00Z' : null, setup_pending: false, recovery_codes_left: left, session_mfa: on, required: false })

describe('two-step login in workspace settings (optional for owners and staff)', () => {
  it('sets it up: password, QR code, first code, recovery codes', async () => {
    let on = false
    const api = fakeApi([
      ({ path }) => (path === '/v1/identity/mfa' ? { body: status(on) } : undefined),
      ({ path }) => (path === '/v1/identity/mfa/totp/setup' ? { body: { secret: 'JBSWY3DPEHPK3PXP', otpauth_url: 'otpauth://totp/Owletly:o?secret=JBSWY3DPEHPK3PXP', issuer: 'Owletly', account: 'owner@test' } } : undefined),
      ({ path }) => {
        if (path !== '/v1/identity/mfa/totp/enable') return undefined
        on = true
        return { body: { recovery_codes: ['aaaa-1111'], session: { access_token: 'new.token.sig', token_type: 'Bearer', expires_at: '', user: {}, tenant: null, roles: [], tenants: [] } } }
      },
    ])
    renderAt(<TwoStepCard />, { path: '/settings', client: api.client, roles: ['owner'] })
    expect(await screen.findByText('Off. Anyone with your password can sign in.')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Set up two-step login' }))
    const dialog = await screen.findByRole('dialog')
    await userEvent.type(within(dialog).getByLabelText(/Your password/), 'pw-123456')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Continue' }))
    await within(dialog).findByRole('img', { name: /QR code/ })
    await userEvent.type(within(dialog).getByRole('textbox', { name: /6-digit code/ }), '123456')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Turn on two-step login' }))
    expect(await within(dialog).findByText('aaaa-1111')).toBeInTheDocument()
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /I stored these codes/ }))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Continue' }))
    expect(await screen.findByText(/On\. 10 recovery codes left/)).toBeInTheDocument()
  })

  it('turns it off with the password and a code', async () => {
    const api = fakeApi([
      ({ path }) => (path === '/v1/identity/mfa' ? { body: status(true, 3) } : undefined),
      ({ path }) => (path === '/v1/identity/mfa/totp/disable' ? { status: 204, body: null } : undefined),
    ])
    renderAt(<TwoStepCard />, { path: '/settings', client: api.client, roles: ['owner'] })
    await userEvent.click(await screen.findByRole('button', { name: 'Turn off' }))
    const dialog = await screen.findByRole('dialog')
    await userEvent.type(within(dialog).getByLabelText(/Your password/), 'pw-123456')
    await userEvent.type(within(dialog).getByRole('textbox', { name: /Code from your authenticator app/ }), '654321')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Turn off' }))
    await waitFor(() => expect(api.calls.find((c) => c.path === '/v1/identity/mfa/totp/disable')?.body).toEqual({ password: 'pw-123456', code: '654321' }))
  })
})
