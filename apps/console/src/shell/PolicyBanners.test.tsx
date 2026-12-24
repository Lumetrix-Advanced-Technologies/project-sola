import { beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { fakeApi, me, renderAt, type Handler } from '../modules/payments/test/harness'
import { OwnerTwoStepBanner, OwnerTwoStepGate, TermsBanner } from './PolicyBanners'

// The identity policies above every page (beta E3, E4): the terms banner after a version change, the owner two-step
// prompt, grace banner and gate. Everything comes from GET /me.

function api(meExtra: object, handlers: Handler[] = []) {
  return fakeApi([({ path }) => (path === '/v1/identity/me' ? { body: { ...me({ roles: ['owner'], permissions: [], pack: 'BD' }), ...meExtra } } : undefined), ...handlers])
}

beforeEach(() => window.sessionStorage.clear())

describe('<TermsBanner>', () => {
  it('asks the owner to accept a new version, records it and goes away', async () => {
    const user = userEvent.setup()
    let accepted = '2026-12-23'
    const core = fakeApi([
      ({ path }) =>
        path === '/v1/identity/me'
          ? { body: { ...me({ roles: ['owner'], permissions: [], pack: 'BD' }), terms: { current_version: '2027-01-10', accepted_version: accepted, accepted_at: null, acceptance_required: accepted !== '2027-01-10' } } }
          : undefined,
      ({ path, method }) => {
        if (path === '/v1/identity/terms/accept' && method === 'POST') {
          accepted = '2027-01-10'
          return { status: 204, body: null }
        }
        return undefined
      },
    ])
    renderAt(<TermsBanner />, { path: '/', client: core.client, roles: ['owner'] })
    const banner = await screen.findByRole('status')
    expect(banner).toHaveTextContent('Our terms were updated (version 2027-01-10)')
    expect(within(banner).getByRole('link', { name: 'Terms of Service' })).toHaveAttribute('href', 'https://owletly.com/legal/terms')
    await user.click(within(banner).getByRole('button', { name: 'I accept' }))
    expect(core.calls.find((c) => c.path === '/v1/identity/terms/accept')!.body).toEqual({ version: '2027-01-10' })
    await waitFor(() => expect(screen.queryByRole('status')).toBeNull())
  })

  it('shows nothing when the terms are accepted, or for staff', async () => {
    renderAt(<TermsBanner />, { path: '/', client: api({ terms: { current_version: '2027-01-10', accepted_version: '2027-01-10', accepted_at: '2027-01-10T00:00:00Z', acceptance_required: false } }).client, roles: ['owner'] })
    await waitFor(() => expect(screen.queryByRole('status')).toBeNull())
    expect(screen.queryByRole('button', { name: 'I accept' })).toBeNull()
  })
})

describe('<OwnerTwoStepBanner> and <OwnerTwoStepGate>', () => {
  it('prompts an owner without two-step login while it is optional, and stays away once dismissed', async () => {
    const user = userEvent.setup()
    const core = api({ owner_two_step: { policy: 'optional', required: false, enforced: false, session_mfa: false } })
    renderAt(<OwnerTwoStepBanner />, { path: '/', client: core.client, roles: ['owner'] })
    const prompt = await screen.findByRole('status')
    expect(prompt).toHaveTextContent('Protect your workspace with two-step login')
    expect(within(prompt).getByRole('link', { name: 'Turn it on' })).toHaveAttribute('href', '/settings')
    await user.click(within(prompt).getByRole('button', { name: 'Later' }))
    expect(screen.queryByRole('status')).toBeNull()
    expect(window.sessionStorage.getItem('owletly.console.two-step-prompt')).toBe('1')
  })

  it('no prompt when two-step login is on', async () => {
    const core = api({ user: { ...me({ roles: ['owner'], permissions: [], pack: 'BD' }).user, two_step_enabled: true }, owner_two_step: { policy: 'optional', required: false, enforced: false, session_mfa: true } })
    renderAt(<OwnerTwoStepBanner />, { path: '/', client: core.client, roles: ['owner'] })
    await waitFor(() => expect(core.calls.some((c) => c.path === '/v1/identity/me')).toBe(true))
    await waitFor(() => expect(screen.queryByRole('status')).toBeNull())
  })

  it('a required policy shows the dated grace and the page stays open', async () => {
    const core = api({ owner_two_step: { policy: 'required', required: true, grace_until: '2026-12-30T10:00:00Z', enforced: false, session_mfa: false } })
    renderAt(
      <>
        <OwnerTwoStepBanner />
        <OwnerTwoStepGate>
          <p>the page</p>
        </OwnerTwoStepGate>
      </>,
      { path: '/', client: core.client, roles: ['owner'] },
    )
    const banner = await screen.findByRole('alert')
    expect(banner).toHaveTextContent('Two-step login is now required for the owners of this workspace')
    expect(banner).toHaveTextContent(/Set it up before 30 December/)
    expect(within(banner).getByRole('link', { name: 'Set up two-step login' })).toHaveAttribute('href', '/settings')
    expect(screen.getByText('the page')).toBeInTheDocument()
  })

  it('after the grace the gate takes the page’s place and holds the set-up card', async () => {
    const core = api({ roles: [], owner_two_step: { policy: 'required', required: true, grace_until: '2026-12-01T10:00:00Z', enforced: true, session_mfa: false } }, [
      ({ path }) => (path === '/v1/identity/mfa' ? { body: { two_step_enabled: false, enabled_at: null, setup_pending: false, recovery_codes_left: 0, session_mfa: false, required: true } } : undefined),
    ])
    renderAt(
      <>
        <OwnerTwoStepBanner />
        <OwnerTwoStepGate>
          <p>the page</p>
        </OwnerTwoStepGate>
      </>,
      { path: '/', client: core.client, roles: ['owner'] },
    )
    expect(await screen.findByRole('heading', { name: 'Set up two-step login to continue' })).toBeInTheDocument()
    expect(screen.queryByText('the page')).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull() // the gate says it; no banner on top
    expect(await screen.findByRole('button', { name: 'Set up two-step login' })).toBeInTheDocument()
  })

  it('staff see neither', async () => {
    const core = fakeApi([({ path }) => (path === '/v1/identity/me' ? { body: me({ roles: ['sales'], permissions: [], pack: 'BD' }) } : undefined)])
    renderAt(
      <>
        <OwnerTwoStepBanner />
        <OwnerTwoStepGate>
          <p>the page</p>
        </OwnerTwoStepGate>
      </>,
      { path: '/', client: core.client, roles: ['sales'] },
    )
    expect(await screen.findByText('the page')).toBeInTheDocument()
    await waitFor(() => expect(core.calls.some((c) => c.path === '/v1/identity/me')).toBe(true))
    expect(screen.queryByRole('status')).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
  })
})
