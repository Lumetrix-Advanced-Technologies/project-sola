import { describe, expect, it } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes } from 'react-router'
import { createAuthStore } from '@owletly/sdk'
import { OwletlyProvider, createOwletlyQueryClient } from '@owletly/sdk/react'
import { fakeApi, type Handler } from '../modules/payments/test/harness'
import { SignupPage, signupProblem, slugInput, slugify } from './SignupPage'

const INFO = { open: true, invite_only: false, countries: [{ code: 'BD', name: 'Bangladesh' }, { code: 'AU', name: 'Australia' }], terms_version: '2026-12-23', password_min_length: 10 }
const info = (extra: object = {}): Handler => ({ path, method }) => (path === '/public/v1/identity/signup' && method === 'GET' ? { body: { ...INFO, ...extra } } : undefined)
const problem = (status: number, code: string, extra: object = {}) => ({ status, body: { type: `urn:owletly:problem:${code}`, title: 'x', status, code, detail: code, ...extra } })
const signedUp = (extra: object = {}) => ({
  status: 201,
  body: { token_type: 'Bearer', expires_at: '', email_verification_required: true, user: { id: 'u1', email: 'nasrin@khulna-crafts.test', name: 'Nasrin', email_verified: false }, tenant: { id: 't1', slug: 'khulna-crafts', name: 'Khulna Crafts', roles: ['owner'] }, roles: ['owner'], tenants: [], ...extra },
})

function setup(handlers: Handler[]) {
  const api = fakeApi(handlers)
  const auth = createAuthStore({ persist: false })
  render(
    <MemoryRouter initialEntries={['/signup']}>
      <OwletlyProvider client={api.client} auth={auth} queryClient={createOwletlyQueryClient()}>
        <Routes>
          <Route path="/signup" element={<SignupPage />} />
          <Route path="/verify" element={<p>verify page</p>} />
          <Route path="/login" element={<p>sign-in page</p>} />
          <Route path="*" element={<p>console home</p>} />
        </Routes>
      </OwletlyProvider>
    </MemoryRouter>,
  )
  return { api, auth }
}

async function fillForm(user: ReturnType<typeof userEvent.setup>) {
  await user.type(await screen.findByRole('textbox', { name: /Business name/ }), 'Khulna Crafts')
  await user.type(screen.getByRole('textbox', { name: /Your name/ }), 'Nasrin Akter')
  await user.type(screen.getByRole('textbox', { name: /Work email/ }), 'nasrin@khulna-crafts.test')
  await user.type(screen.getByLabelText(/^Password/), 'a quiet owl at dawn')
}

// Public sign-up (beta E3, D-1691): the countries the beta is open to, the terms by version, the inbox screen after,
// the waiting list for everyone else, and what each refusal means.
describe('<SignupPage>', () => {
  it('offers the open countries, suggests the workspace address, needs the terms ticked, and ends on the inbox screen', async () => {
    const user = userEvent.setup()
    const { api, auth } = setup([info(), ({ path, method }) => (path === '/public/v1/identity/auth/signup' && method === 'POST' ? signedUp() : undefined)])
    const country = await screen.findByRole('combobox', { name: /Country/ })
    expect(within(country).getAllByRole('option').map((o) => o.textContent)).toEqual(['Bangladesh', 'Australia', 'Another country'])
    expect(country).toHaveValue('BD')
    await fillForm(user)
    expect(screen.getByRole('textbox', { name: /Workspace address/ })).toHaveValue('khulna-crafts')
    const terms = screen.getByRole('checkbox')
    expect(screen.getByText(/\(version 2026-12-23\)/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Terms of Service' })).toHaveAttribute('href', 'https://owletly.com/legal/terms')
    expect(screen.getByRole('link', { name: 'Privacy Policy' })).toHaveAttribute('href', 'https://owletly.com/legal/privacy')
    const submit = screen.getByRole('button', { name: 'Create workspace' })
    expect(submit).toBeDisabled()
    await user.click(terms)
    expect(submit).toBeEnabled()
    await user.click(submit)
    expect(await screen.findByText('verify page')).toBeInTheDocument()
    const call = api.calls.find((c) => c.path === '/public/v1/identity/auth/signup')!
    expect(call.body).toEqual({ tenant_name: 'Khulna Crafts', slug: 'khulna-crafts', country: 'BD', email: 'nasrin@khulna-crafts.test', password: 'a quiet owl at dawn', name: 'Nasrin Akter', accepted_terms_version: '2026-12-23' })
    expect(call.headers.authorization).toBeUndefined()
    expect(auth.getToken()).toBeFalsy()
  })

  it('a workspace address typed by hand is kept and cleaned', async () => {
    const user = userEvent.setup()
    setup([info()])
    const slug = await screen.findByRole('textbox', { name: /Workspace address/ })
    await user.type(slug, 'My Shop!')
    expect(slug).toHaveValue('my-shop-')
    await user.type(screen.getByRole('textbox', { name: /Business name/ }), 'Another Name')
    expect(slug).toHaveValue('my-shop-')
    expect(slugify('  Khulna  Crafts & Co. ')).toBe('khulna-crafts-co')
    expect(slugInput('Ñandú-')).toBe('nandu-')
    expect(slugify('a'.repeat(80))).toHaveLength(63)
  })

  it('another country turns the form into the waiting list', async () => {
    const user = userEvent.setup()
    const { api } = setup([info(), ({ path, method }) => (path === '/public/v1/identity/waitlist' && method === 'POST' ? { status: 202, body: { accepted: true } } : undefined)])
    await user.type(await screen.findByRole('textbox', { name: /Business name/ }), 'Nairobi Shop')
    await user.selectOptions(screen.getByRole('combobox', { name: /Country/ }), 'OTHER')
    const list = screen.getByRole('form', { name: 'Waiting list' })
    expect(list).toHaveTextContent('Owletly is not open in your country yet')
    expect(screen.queryByRole('button', { name: 'Create workspace' })).toBeNull()
    await user.type(within(list).getByRole('textbox', { name: /Work email/ }), 'amina@nairobi-shop.test')
    await user.click(within(list).getByRole('button', { name: 'Tell me when I can sign up' }))
    expect(await screen.findByRole('status')).toHaveTextContent('You are on the list')
    expect(api.calls.find((c) => c.path === '/public/v1/identity/waitlist')!.body).toEqual({ email: 'amina@nairobi-shop.test', tenant_name: 'Nairobi Shop' })
  })

  it('while Owletly is invite-only the sign-up joins the waiting list and says so', async () => {
    const user = userEvent.setup()
    setup([info({ invite_only: true }), ({ path, method }) => (path === '/public/v1/identity/auth/signup' && method === 'POST' ? { status: 202, body: { accepted: true, waitlisted: true, reason: 'access_allowlist' } } : undefined)])
    expect(await screen.findByRole('note')).toHaveTextContent('Owletly is invite-only right now')
    await fillForm(user)
    await user.click(screen.getByRole('checkbox'))
    await user.click(screen.getByRole('button', { name: 'Join the waiting list' }))
    expect(await screen.findByRole('heading', { name: 'You are on the list' })).toBeInTheDocument()
    expect(screen.getByRole('status')).toHaveTextContent('nasrin@khulna-crafts.test')
    expect(screen.queryByText('verify page')).toBeNull()
  })

  it('a taken workspace address is said under the field; nothing is ever said about the email', async () => {
    const user = userEvent.setup()
    setup([info(), ({ path, method }) => (path === '/public/v1/identity/auth/signup' && method === 'POST' ? problem(409, 'slug_taken') : undefined)])
    await fillForm(user)
    await user.click(screen.getByRole('checkbox'))
    await user.click(screen.getByRole('button', { name: 'Create workspace' }))
    await waitFor(() => expect(screen.getByRole('textbox', { name: /Workspace address/ })).toHaveAccessibleDescription(/That workspace address is taken/))
    expect(screen.queryByText(/exists already/)).toBeNull()
    // the server answers an address that has an account like a new sign-up (201, no token), so the same inbox
    // screen follows and the page has no word for "this email exists"
    const p = signupProblem(Object.assign(new (await import('@owletly/sdk')).ProblemError({ type: 'x', title: 'x', status: 409, code: 'email_taken', detail: 'x' }), {}))
    expect(p.fields).toEqual({})
    expect(p.message).not.toMatch(/exists/)
  })

  it('a terms change under the page asks to read and tick again, and reloads the version', async () => {
    const user = userEvent.setup()
    let version = '2026-12-23'
    const { api } = setup([
      ({ path, method }) => (path === '/public/v1/identity/signup' && method === 'GET' ? { body: { ...INFO, terms_version: version } } : undefined),
      ({ path, method }) =>
        path === '/public/v1/identity/auth/signup' && method === 'POST'
          ? { status: 400, body: { type: 'urn:owletly:problem:validation_failed', title: 'x', status: 400, code: 'validation_failed', detail: 'invalid sign-up', current_terms_version: '2027-01-10', errors: [{ field: 'accepted_terms_version', code: 'terms_version_outdated', message: 'the terms changed' }] } }
          : undefined,
    ])
    await fillForm(user)
    await user.click(screen.getByRole('checkbox'))
    version = '2027-01-10'
    await user.click(screen.getByRole('button', { name: 'Create workspace' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Our terms were updated while you were on this page')
    expect(screen.getByRole('checkbox')).not.toBeChecked()
    await waitFor(() => expect(screen.getByText(/\(version 2027-01-10\)/)).toBeInTheDocument())
    expect(api.calls.filter((c) => c.path === '/public/v1/identity/signup')).toHaveLength(2)
  })

  it('a closed sign-up says to write in, and a field error lands under its field', async () => {
    setup([info({ open: false })])
    expect(await screen.findByRole('heading', { name: 'Sign-up is closed right now' })).toBeInTheDocument()
    const p = signupProblem(Object.assign(new (await import('@owletly/sdk')).ProblemError({ type: 'x', title: 'x', status: 400, code: 'validation_failed', detail: 'x', errors: [{ field: 'slug', code: 'invalid_slug', message: '2-63 lowercase letters, digits or dashes' }] }), {}))
    expect(p.fields.slug).toBe('2-63 lowercase letters, digits or dashes')
    expect(p.message).toBeNull()
  })
})
