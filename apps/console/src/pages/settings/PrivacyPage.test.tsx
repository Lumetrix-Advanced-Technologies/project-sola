import { beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { fakeApi, me, renderAt } from '../../modules/payments/test/harness'
import { Component as PrivacyPage } from './PrivacyPage'

beforeEach(() => {
  const proto = HTMLDialogElement.prototype as unknown as { showModal?: () => void; close?: () => void }
  proto.showModal = function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  }
  proto.close = function (this: HTMLDialogElement) {
    this.removeAttribute('open')
  }
})

const ownerMe = ({ path }: { path: string }) => (path === '/v1/identity/me' ? { body: me({ roles: ['owner'], permissions: ['*'], pack: 'BD' }) } : undefined)
const inAnHour = () => new Date(Date.now() + 3600_000).toISOString()
const in30Days = () => new Date(Date.now() + 30 * 86400_000).toISOString()

describe('Settings → Privacy (beta E7)', () => {
  it('asks for an export, shows it building, then the 24-hour link', async () => {
    let status = 'none'
    const api = fakeApi([
      ownerMe,
      ({ method, path }) => {
        if (path !== '/v1/identity/privacy/exports' || method !== 'POST') return undefined
        status = 'pending'
        return { status: 202, body: { id: 'x1', status: 'pending', requested_at: new Date().toISOString(), size_bytes: 0, row_count: 0, modules: [] } }
      },
      ({ path }) => {
        if (path !== '/v1/identity/privacy') return undefined
        const exp =
          status === 'none'
            ? null
            : status === 'pending'
              ? { id: 'x1', status: 'pending', requested_at: new Date().toISOString(), size_bytes: 0, row_count: 0, modules: [] }
              : { id: 'x1', status: 'ready', requested_at: new Date().toISOString(), expires_at: inAnHour(), size_bytes: 2048, row_count: 120, modules: ['identity', 'crm'], download_url: 'http://core.test/public/v1/identity/privacy/exports/x1/download?exp=1&sig=s' }
        return { body: { export: exp, closure: null, kept: ['billing.invoices'], export_next_allowed_at: status === 'none' ? undefined : inAnHour() } }
      },
    ])
    renderAt(<PrivacyPage />, { path: '/settings/privacy', client: api.client, roles: ['owner'] })
    expect(await screen.findByText('No export yet. You can ask for one a day.')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Export my workspace' }))
    expect(await screen.findByText(/Building the archive/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Export my workspace' })).toBeDisabled()
    status = 'ready'
    // the page polls while the archive is built; here the next read shows it ready
    await waitFor(() => expect(screen.queryByText(/Building the archive/)).not.toBeInTheDocument(), { timeout: 8000 })
    const link = await screen.findByRole('link', { name: /Download archive/ })
    expect(link).toHaveAttribute('href', 'http://core.test/public/v1/identity/privacy/exports/x1/download?exp=1&sig=s')
    expect(screen.getByText(/2\.0 KB, 120 rows, 2 modules/)).toBeInTheDocument()
    // one a day: the button stays off until next_allowed_at
    expect(screen.getByRole('button', { name: 'Export my workspace' })).toBeDisabled()
  }, 15000)

  it('asks to close the workspace with a typed confirmation and a reason, then shows the schedule and cancels', async () => {
    let closure: Record<string, unknown> | null = null
    const api = fakeApi([
      ownerMe,
      ({ method, path, body }) => {
        if (path !== '/v1/identity/privacy/closure') return undefined
        if (method === 'POST') {
          closure = { status: 'pending_confirmation', requested_at: new Date().toISOString(), confirm_expires_at: inAnHour(), reason: (body as { reason: string }).reason }
          return { status: 202, body: closure }
        }
        closure = { ...closure, status: 'cancelled' }
        return { body: closure }
      },
      ({ path }) => (path === '/v1/identity/privacy' ? { body: { export: null, closure: closure?.status === 'cancelled' ? null : closure, kept: ['billing.invoices', 'billing.subscriptions'] } } : undefined),
    ])
    renderAt(<PrivacyPage />, { path: '/settings/privacy', client: api.client, roles: ['owner'] })
    await userEvent.click(await screen.findByRole('button', { name: 'Close workspace…' }))
    const dialog = await screen.findByRole('dialog')
    await userEvent.type(within(dialog).getByLabelText(/Why are you closing it/), 'moving to a new system')
    const confirm = within(dialog).getByRole('button', { name: 'Email me the confirmation link' })
    expect(confirm).toBeDisabled()
    // the typed confirmation is the workspace id from /me (the harness's workspace is "shop")
    await userEvent.type(within(dialog).getByLabelText(/Type .*shop.* to confirm/), 'shop')
    await waitFor(() => expect(confirm).toBeEnabled())
    await userEvent.click(confirm)
    await waitFor(() => expect(api.calls.find((c) => c.method === 'POST' && c.path === '/v1/identity/privacy/closure')?.body).toEqual({ reason: 'moving to a new system' }))
    expect(await screen.findByText(/Waiting for your confirmation/)).toBeInTheDocument()
    expect(screen.getByText('Awaiting confirmation')).toBeInTheDocument()
    expect(screen.getByText(/Kept for the statutory period: billing\.invoices, billing\.subscriptions/)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Cancel the request' }))
    await waitFor(() => expect(api.calls.some((c) => c.method === 'DELETE' && c.path === '/v1/identity/privacy/closure')).toBe(true))
    expect(await screen.findByRole('button', { name: 'Close workspace…' })).toBeInTheDocument()
  })

  it('confirms from the emailed link and shows the 30-day schedule', async () => {
    const token = 'A'.repeat(43)
    let confirmed = false
    const api = fakeApi([
      ownerMe,
      ({ method, path, body }) => {
        if (path !== '/public/v1/identity/privacy/closure/confirm' || method !== 'POST') return undefined
        expect(body).toEqual({ token })
        confirmed = true
        return { body: { status: 'scheduled', requested_at: new Date().toISOString(), confirmed_at: new Date().toISOString(), scheduled_for: in30Days() } }
      },
      ({ path }) =>
        path === '/v1/identity/privacy'
          ? { body: { export: null, closure: confirmed ? { status: 'scheduled', requested_at: new Date().toISOString(), confirmed_at: new Date().toISOString(), scheduled_for: in30Days() } : { status: 'pending_confirmation', requested_at: new Date().toISOString() }, kept: [] } }
          : undefined,
    ])
    renderAt(<PrivacyPage />, { path: `/settings/privacy?closure=${token}`, client: api.client, roles: ['owner'] })
    expect(await screen.findByText(/Everything in this workspace is deleted on/)).toBeInTheDocument()
    expect(screen.getByText('Scheduled')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Cancel closing' })).toBeEnabled()
    // the public confirm never carries the merchant's bearer token
    const call = api.calls.find((c) => c.path === '/public/v1/identity/privacy/closure/confirm')
    expect(call?.headers.authorization).toBeUndefined()
  })

  it('tells a dead link apart and keeps non-owners out', async () => {
    const api = fakeApi([
      ownerMe,
      ({ path }) => (path === '/public/v1/identity/privacy/closure/confirm' ? { status: 401, body: { type: 'urn:owletly:problem:invalid_token', title: 'Unauthorized', status: 401, code: 'invalid_token' } } : undefined),
      ({ path }) => (path === '/v1/identity/privacy' ? { body: { export: null, closure: null, kept: [] } } : undefined),
    ])
    renderAt(<PrivacyPage />, { path: `/settings/privacy?closure=${'B'.repeat(43)}`, client: api.client, roles: ['owner'] })
    expect(await screen.findByRole('alert')).toHaveTextContent(/not valid any more/)
    const staff = fakeApi([ownerMe])
    renderAt(<PrivacyPage />, { path: '/settings/privacy', client: staff.client, roles: ['sales'] })
    expect(await screen.findByText('Only a workspace owner can export or close the workspace.')).toBeInTheDocument()
    expect(staff.calls.some((c) => c.path === '/v1/identity/privacy')).toBe(false)
  })

  // beta D5: the training-data opt-in appears only while the programme is open, off by default; the owner's switch PUTs it
  it('shows the training opt-in only when the programme is open and switches it', async () => {
    let view = { available: true, opted_in: false, effective: false }
    const api = fakeApi([
      ownerMe,
      ({ method, path, body }) => {
        if (path !== '/v1/closer/training-consent') return undefined
        if (method === 'PUT') view = { ...view, opted_in: (body as { opted_in: boolean }).opted_in, effective: (body as { opted_in: boolean }).opted_in }
        return { body: view }
      },
      ({ path }) => (path === '/v1/identity/privacy' ? { body: { export: null, closure: null, kept: [] } } : undefined),
    ])
    renderAt(<PrivacyPage />, { path: '/settings/privacy', client: api.client, roles: ['owner'] })
    const sw = await screen.findByRole('switch', { name: /improve Owletly's AI/ })
    expect(sw).toHaveAttribute('aria-checked', 'false')
    expect(screen.getByText(/never anything from Shopify, Facebook, Instagram, WhatsApp/)).toBeInTheDocument()
    await userEvent.click(sw)
    await waitFor(() => expect(api.calls.find((c) => c.method === 'PUT' && c.path === '/v1/closer/training-consent')?.body).toEqual({ opted_in: true }))
    await waitFor(() => expect(screen.getByRole('switch', { name: /improve Owletly's AI/ })).toHaveAttribute('aria-checked', 'true'))
  })

  it('hides the training opt-in while the programme is closed', async () => {
    const closed = fakeApi([
      ownerMe,
      ({ path }) => (path === '/v1/closer/training-consent' ? { body: { available: false, opted_in: false, effective: false } } : undefined),
      ({ path }) => (path === '/v1/identity/privacy' ? { body: { export: null, closure: null, kept: [] } } : undefined),
    ])
    renderAt(<PrivacyPage />, { path: '/settings/privacy', client: closed.client, roles: ['owner'] })
    expect(await screen.findByText('No export yet. You can ask for one a day.')).toBeInTheDocument()
    await waitFor(() => expect(closed.calls.some((c) => c.path === '/v1/closer/training-consent')).toBe(true))
    await new Promise((r) => setTimeout(r, 50)) // the consent read has answered
    expect(screen.queryByRole('switch')).not.toBeInTheDocument()
    expect(screen.queryByText("Improve Owletly's AI")).not.toBeInTheDocument()
  })

  // review of D5a: a programme switched off never hides a consent the owner gave, so they can withdraw it, and its
  // reopening never opts the workspace in unseen
  it('keeps a given consent visible and withdrawable while the programme is paused', async () => {
    let view = { available: false, opted_in: true, effective: false }
    const api = fakeApi([
      ownerMe,
      ({ method, path, body }) => {
        if (path !== '/v1/closer/training-consent') return undefined
        if (method === 'PUT') view = { ...view, opted_in: (body as { opted_in: boolean }).opted_in }
        return { body: view }
      },
      ({ path }) => (path === '/v1/identity/privacy' ? { body: { export: null, closure: null, kept: [] } } : undefined),
    ])
    renderAt(<PrivacyPage />, { path: '/settings/privacy', client: api.client, roles: ['owner'] })
    const sw = await screen.findByRole('switch', { name: /improve Owletly's AI/ })
    expect(sw).toHaveAttribute('aria-checked', 'true')
    expect(sw).not.toBeDisabled()
    expect(screen.getByText(/The programme is paused for this workspace/)).toBeInTheDocument()
    await userEvent.click(sw)
    await waitFor(() => expect(api.calls.find((c) => c.method === 'PUT' && c.path === '/v1/closer/training-consent')?.body).toEqual({ opted_in: false }))
  })
})
