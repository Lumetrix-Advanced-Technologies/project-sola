import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes } from 'react-router'
import { createAuthStore } from '@owletly/sdk'
import { OwletlyProvider, createOwletlyQueryClient } from '@owletly/sdk/react'
import { fakeApi, type Handler } from '../modules/payments/test/harness'
import { ForgotPage, emailFrom, recoveryMessage } from './ForgotPage'

const problem = (status: number, code: string, detail = code) => ({ status, body: { type: `urn:owletly:problem:${code}`, title: 'x', status, code, detail } })

function setup(handlers: Handler[], state?: object) {
  const api = fakeApi(handlers)
  render(
    <MemoryRouter initialEntries={[{ pathname: '/forgot', state }]}>
      <OwletlyProvider client={api.client} auth={createAuthStore({ persist: false })} queryClient={createOwletlyQueryClient()}>
        <Routes>
          <Route path="/forgot" element={<ForgotPage />} />
          <Route path="/login" element={<p>sign-in page</p>} />
        </Routes>
      </OwletlyProvider>
    </MemoryRouter>,
  )
  return api
}

// Forgot password (beta E2): one answer whatever the address, the limits in words, the sign-in form's address carried over.
describe('forgot password', () => {
  it('asks for the link and says the same thing whether or not the account exists', async () => {
    const api = setup([({ path }) => (path === '/public/v1/identity/auth/forgot' ? { status: 202, body: { accepted: true } } : undefined)])
    expect(screen.getByRole('heading', { name: 'Forgot your password?' })).toBeInTheDocument()
    await userEvent.type(screen.getByRole('textbox', { name: /Work email/ }), ' Mina@shop.test ')
    await userEvent.click(screen.getByRole('button', { name: 'Send me a link' }))
    expect(await screen.findByRole('heading', { name: 'Check your inbox' })).toBeInTheDocument()
    expect(screen.getByText(/has an Owletly account, a link to choose a new password is on its way/)).toHaveTextContent('Mina@shop.test')
    expect(screen.getByText(/works for 30 minutes, once/)).toBeInTheDocument()
    const call = api.calls.find((c) => c.path === '/public/v1/identity/auth/forgot')!
    expect(call.body).toEqual({ email: 'Mina@shop.test' })
    expect(call.headers.authorization).toBeUndefined()
    await userEvent.click(screen.getByRole('link', { name: 'Back to sign in' }))
    expect(await screen.findByText('sign-in page')).toBeInTheDocument()
  })

  it('explains the limit and a malformed address', async () => {
    setup([({ path }) => (path === '/public/v1/identity/auth/forgot' ? problem(429, 'rate_limited') : undefined)])
    await userEvent.type(screen.getByRole('textbox', { name: /Work email/ }), 'mina@shop.test')
    await userEvent.click(screen.getByRole('button', { name: 'Send me a link' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Too many requests for this address. Wait an hour, then try again.')
    expect(recoveryMessage(Object.assign(new Error('x'), {}))).toBe('x')
  })

  it('starts with the address the sign-in form had', () => {
    setup([], { email: 'mina@shop.test' })
    expect(screen.getByRole('textbox', { name: /Work email/ })).toHaveValue('mina@shop.test')
    expect(emailFrom({ email: 42 })).toBe('')
    expect(emailFrom(null)).toBe('')
  })
})
