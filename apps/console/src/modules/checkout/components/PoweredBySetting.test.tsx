import { describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { fakeApi, renderAt } from '../../payments/test/harness'
import { PoweredBySetting } from './PoweredBySetting'

// D-587: "Powered by owletly" is a merchant setting, on by default, that the merchant turns off themselves.
describe('PoweredBySetting', () => {
  it('turns the line off with PUT /v1/checkout/settings', async () => {
    const api = fakeApi([
      ({ method, path, body }) =>
        method === 'PUT' && path === '/v1/checkout/settings'
          ? { body: { settings: { show_powered_by: (body as { show_powered_by: boolean }).show_powered_by } } }
          : undefined,
    ])
    renderAt(<PoweredBySetting on canChange />, { path: '/', client: api.client, roles: ['owner'] })
    const sw = screen.getByRole('switch', { name: /Powered by owletly/ })
    expect(sw).toHaveAttribute('aria-checked', 'true')
    await userEvent.click(sw)
    await waitFor(() => expect(api.calls.find((c) => c.method === 'PUT')?.body).toEqual({ show_powered_by: false }))
  })

  it('is read-only without checkout.settings.manage', () => {
    const api = fakeApi([])
    renderAt(<PoweredBySetting on={false} canChange={false} />, { path: '/', client: api.client, roles: ['viewer'] })
    const sw = screen.getByRole('switch', { name: /Powered by owletly/ })
    expect(sw).toBeDisabled()
    expect(sw).toHaveAttribute('aria-checked', 'false')
    expect(screen.getByText(/customers see only your shop’s name and colours/)).toBeInTheDocument()
  })

  it('shows the problem when the save is refused', async () => {
    const api = fakeApi([
      ({ method }) =>
        method === 'PUT'
          ? { status: 403, body: { type: 'urn:owletly:problem:forbidden', title: 'Forbidden', status: 403, code: 'forbidden', detail: 'missing permission' } }
          : undefined,
    ])
    renderAt(<PoweredBySetting on canChange />, { path: '/', client: api.client, roles: ['owner'] })
    await userEvent.click(screen.getByRole('switch', { name: /Powered by owletly/ }))
    expect(await screen.findByText('Could not save the setting')).toBeInTheDocument()
    expect(screen.getByRole('switch', { name: /Powered by owletly/ })).toHaveAttribute('aria-checked', 'true')
  })
})
