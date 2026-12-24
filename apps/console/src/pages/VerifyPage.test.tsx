import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes } from 'react-router'
import { createAuthStore } from '@owletly/sdk'
import { OwletlyProvider, createOwletlyQueryClient } from '@owletly/sdk/react'
import { fakeApi, type Handler } from '../modules/payments/test/harness'
import { VerifyPage } from './VerifyPage'

const problem = (status: number, code: string) => ({ status, body: { type: `urn:owletly:problem:${code}`, title: 'x', status, code, detail: code } })

function setup(handlers: Handler[], entry: string | { pathname: string; state: object } = '/verify') {
  const api = fakeApi(handlers)
  render(
    <MemoryRouter initialEntries={[entry]}>
      <OwletlyProvider client={api.client} auth={createAuthStore({ persist: false })} queryClient={createOwletlyQueryClient()}>
        <Routes>
          <Route path="/verify" element={<VerifyPage />} />
          <Route path="/login" element={<p>sign-in page</p>} />
        </Routes>
      </OwletlyProvider>
    </MemoryRouter>,
  )
  return api
}

// Email verification (beta E1): the link confirms at once; a spent link offers a new one; the inbox screen resends.
describe('email verification', () => {
  it('confirms the address with the link’s token and sends the person to sign in', async () => {
    const api = setup([({ path }) => (path === '/public/v1/identity/auth/verify-email' ? { body: { verified: true, email: 'nasrin@khulna-crafts.test' } } : undefined)], '/verify?token=tok-abc')
    expect(await screen.findByRole('heading', { name: 'Email confirmed' })).toBeInTheDocument()
    expect(screen.getByText(/is yours\. Sign in to open your workspace/)).toHaveTextContent('nasrin@khulna-crafts.test')
    const calls = api.calls.filter((c) => c.path === '/public/v1/identity/auth/verify-email')
    expect(calls.map((c) => c.body)).toEqual([{ token: 'tok-abc' }])
    expect(calls[0]!.headers.authorization).toBeUndefined()
    await userEvent.click(screen.getByRole('link', { name: 'Sign in' }))
    expect(await screen.findByText('sign-in page')).toBeInTheDocument()
  })

  it('a spent or expired link offers a fresh one by email', async () => {
    const api = setup(
      [
        ({ path }) => (path === '/public/v1/identity/auth/verify-email' ? problem(401, 'invalid_token') : undefined),
        ({ path }) => (path === '/public/v1/identity/auth/resend-verification' ? { status: 202, body: { accepted: true } } : undefined),
      ],
      '/verify?token=old',
    )
    expect(await screen.findByRole('heading', { name: 'This link is not valid any more' })).toBeInTheDocument()
    await userEvent.type(screen.getByRole('textbox', { name: /Work email/ }), 'nasrin@khulna-crafts.test')
    await userEvent.click(screen.getByRole('button', { name: 'Send me a new link' }))
    expect(await screen.findByRole('status')).toHaveTextContent('has an unconfirmed account, a new link is on its way')
    expect(api.calls.find((c) => c.path === '/public/v1/identity/auth/resend-verification')!.body).toEqual({ email: 'nasrin@khulna-crafts.test' })
  })

  it('after a sign-up it says to check the inbox and can resend without retyping the address', async () => {
    const api = setup([({ path }) => (path === '/public/v1/identity/auth/resend-verification' ? { status: 202, body: { accepted: true } } : undefined)], {
      pathname: '/verify',
      state: { email: 'nasrin@khulna-crafts.test' },
    })
    expect(screen.getByRole('heading', { name: 'Check your inbox' })).toBeInTheDocument()
    expect(screen.getByText(/We sent a link to/)).toHaveTextContent('nasrin@khulna-crafts.test')
    // the same screen follows a sign-up with an address that has an account (the server never says which)
    expect(screen.getByText(/Already have an Owletly account with this address/)).toBeInTheDocument()
    expect(screen.queryByRole('textbox')).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Send the link again' }))
    expect(await screen.findByRole('status')).toBeInTheDocument()
    expect(api.calls.at(-1)!.body).toEqual({ email: 'nasrin@khulna-crafts.test' })
  })

  it('a refused sign-in explains that the address comes first, and the limit in words', async () => {
    setup([({ path }) => (path === '/public/v1/identity/auth/resend-verification' ? problem(429, 'rate_limited') : undefined)], {
      pathname: '/verify',
      state: { email: 'nasrin@khulna-crafts.test', reason: 'sign-in' },
    })
    expect(screen.getByRole('heading', { name: 'Confirm your email first' })).toBeInTheDocument()
    expect(screen.getByText(/when you signed up/)).toBeInTheDocument()
    expect(screen.queryByText(/Already have an Owletly account/)).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Send the link again' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Too many requests for this address')
  })
})
