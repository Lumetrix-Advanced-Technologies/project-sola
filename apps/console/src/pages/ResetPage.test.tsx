import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes } from 'react-router'
import { createAuthStore } from '@owletly/sdk'
import { OwletlyProvider, createOwletlyQueryClient } from '@owletly/sdk/react'
import { fakeApi, type Handler } from '../modules/payments/test/harness'
import { ResetPage } from './ResetPage'

const problem = (status: number, code: string, extra: object = {}) => ({ status, body: { type: `urn:owletly:problem:${code}`, title: 'x', status, code, detail: code, ...extra } })

function setup(handlers: Handler[], path = '/reset?token=tok-abc') {
  const api = fakeApi(handlers)
  render(
    <MemoryRouter initialEntries={[path]}>
      <OwletlyProvider client={api.client} auth={createAuthStore({ persist: false })} queryClient={createOwletlyQueryClient()}>
        <Routes>
          <Route path="/reset" element={<ResetPage />} />
          <Route path="/login" element={<p>sign-in page</p>} />
          <Route path="/forgot" element={<p>forgot page</p>} />
        </Routes>
      </OwletlyProvider>
    </MemoryRouter>,
  )
  return api
}

async function choose(password: string) {
  await userEvent.type(screen.getByLabelText(/^New password/), password)
  await userEvent.type(screen.getByLabelText(/^The same password again/), password)
  await userEvent.click(screen.getByRole('button', { name: 'Save and sign in' }))
}

// Choose a new password from the emailed link (beta E2).
describe('password reset', () => {
  it('sets the password with the link’s token and sends the person to sign in', async () => {
    const api = setup([({ path }) => (path === '/public/v1/identity/auth/reset' ? { status: 204, body: null } : undefined)])
    expect(screen.getByRole('heading', { name: 'Choose a new password' })).toBeInTheDocument()
    await choose('a quiet owl at dawn')
    expect(await screen.findByRole('heading', { name: 'Your password was changed' })).toBeInTheDocument()
    expect(screen.getByText(/Every other sign-in to your account was ended/)).toBeInTheDocument()
    const call = api.calls.find((c) => c.path === '/public/v1/identity/auth/reset')!
    expect(call.body).toEqual({ token: 'tok-abc', password: 'a quiet owl at dawn' })
    expect(call.headers.authorization).toBeUndefined()
    await userEvent.click(screen.getByRole('link', { name: 'Sign in' }))
    expect(await screen.findByText('sign-in page')).toBeInTheDocument()
  })

  it('a spent or expired link offers a new one', async () => {
    setup([({ path }) => (path === '/public/v1/identity/auth/reset' ? problem(401, 'invalid_token') : undefined)])
    await choose('a quiet owl at dawn')
    expect(await screen.findByRole('heading', { name: 'This link is not valid any more' })).toBeInTheDocument()
    await userEvent.click(screen.getByRole('link', { name: 'Ask for a new link' }))
    expect(await screen.findByText('forgot page')).toBeInTheDocument()
  })

  it('shows the server’s word on a refused password under the field', async () => {
    setup([
      ({ path }) =>
        path === '/public/v1/identity/auth/reset' ? problem(400, 'validation_failed', { errors: [{ field: 'password', code: 'too_short', message: 'at least 10 characters' }] }) : undefined,
    ])
    await choose('short one')
    expect(await screen.findByText('at least 10 characters')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Choose a new password' })).toBeInTheDocument()
  })

  it('a link without its code asks for a new one', () => {
    setup([], '/reset')
    expect(screen.getByRole('heading', { name: 'This link is incomplete' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Ask for a new link' })).toHaveAttribute('href', '/forgot')
  })
})
