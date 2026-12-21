import { describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { fakeApi, renderAt } from '../../payments/test/harness'
import { PoweredBySetting, isPaidPlan } from './PoweredBySetting'

// D-587: "Powered by Owletly" is a merchant setting, on by default; B-08 (founders, 2026-12-07): only a paid plan turns it off.
describe('PoweredBySetting', () => {
  it('turns the line off with PUT /v1/checkout/settings', async () => {
    const api = fakeApi([
      ({ method, path, body }) =>
        method === 'PUT' && path === '/v1/checkout/settings'
          ? { body: { settings: { show_powered_by: (body as { show_powered_by: boolean }).show_powered_by } } }
          : undefined,
    ])
    renderAt(<PoweredBySetting on canChange />, { path: '/', client: api.client, roles: ['owner'] })
    const sw = screen.getByRole('switch', { name: /Powered by Owletly/ })
    expect(sw).toHaveAttribute('aria-checked', 'true')
    await userEvent.click(sw)
    await waitFor(() => expect(api.calls.find((c) => c.method === 'PUT')?.body).toEqual({ show_powered_by: false }))
  })

  it('is read-only without checkout.settings.manage', () => {
    const api = fakeApi([])
    renderAt(<PoweredBySetting on={false} canChange={false} />, { path: '/', client: api.client, roles: ['viewer'] })
    const sw = screen.getByRole('switch', { name: /Powered by Owletly/ })
    expect(sw).toBeDisabled()
    expect(sw).toHaveAttribute('aria-checked', 'false')
    expect(screen.getByText(/customers see only your shop’s name and colours/)).toBeInTheDocument()
  })

  it('shows the problem when the save is refused', async () => {
    const api = fakeApi([
      ({ method }) =>
        method === 'PUT'
          ? { status: 403, body: { type: 'urn:Owletly:problem:forbidden', title: 'Forbidden', status: 403, code: 'forbidden', detail: 'missing permission' } }
          : undefined,
    ])
    renderAt(<PoweredBySetting on canChange />, { path: '/', client: api.client, roles: ['owner'] })
    await userEvent.click(screen.getByRole('switch', { name: /Powered by Owletly/ }))
    expect(await screen.findByText('Could not save the setting')).toBeInTheDocument()
    expect(screen.getByRole('switch', { name: /Powered by Owletly/ })).toHaveAttribute('aria-checked', 'true')
  })

  const subscription = (status: string, minor: number) => ({ method, path }: { method: string; path: string }) =>
    method === 'GET' && path === '/v1/billing/subscription' ? { body: { plan: 'x', plan_name: 'X', status, amount: { minor, currency: 'BDT' } } } : undefined

  it('B-08: on the free plan, a trial or the alpha the line always shows and cannot be turned off', async () => {
    const api = fakeApi([subscription('active', 0)])
    renderAt(<PoweredBySetting on={false} canChange />, { path: '/', client: api.client, roles: ['owner'] })
    expect(await screen.findByText(/A paid plan can hide it/)).toBeInTheDocument()
    const sw = screen.getByRole('switch', { name: /Powered by Owletly/ })
    expect(sw).toBeDisabled()
    expect(sw).toHaveAttribute('aria-checked', 'true') // what shoppers see, whatever was saved before
    expect(screen.getByRole('link', { name: 'See plans' })).toHaveAttribute('href', '/billing/modules')
    expect(api.calls.some((c) => c.method === 'PUT')).toBe(false)
  })

  it('B-08: a paid plan turns it off', async () => {
    const api = fakeApi([
      subscription('active', 499000),
      ({ method, path, body }) => (method === 'PUT' && path === '/v1/checkout/settings' ? { body: { settings: body } } : undefined),
    ])
    renderAt(<PoweredBySetting on canChange />, { path: '/', client: api.client, roles: ['owner'] })
    await waitFor(() => expect(api.calls.some((c) => c.path === '/v1/billing/subscription')).toBe(true))
    const sw = screen.getByRole('switch', { name: /Powered by Owletly/ })
    await waitFor(() => expect(sw).toBeEnabled())
    await userEvent.click(sw)
    await waitFor(() => expect(api.calls.find((c) => c.method === 'PUT')?.body).toEqual({ show_powered_by: false }))
  })

  it('B-08: says why when the server answers paid_plan_required', async () => {
    const api = fakeApi([
      ({ method }) =>
        method === 'PUT'
          ? { status: 403, body: { type: 'urn:Owletly:problem:paid_plan_required', title: 'Forbidden', status: 403, code: 'paid_plan_required', detail: 'needs a paid plan' } }
          : undefined,
    ])
    renderAt(<PoweredBySetting on canChange />, { path: '/', client: api.client, roles: ['owner'] })
    await userEvent.click(screen.getByRole('switch', { name: /Powered by Owletly/ }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Hiding “Powered by Owletly” needs a paid Owletly plan.')
  })

  it('reads "paid" as owletly-core does: active, past due or grace, with a price above zero', () => {
    const s = (status: 'trialing' | 'active' | 'past_due' | 'grace' | 'suspended' | 'cancelled', minor: number) => ({ status, amount: { minor, currency: 'BDT' } })
    expect(isPaidPlan(s('active', 100))).toBe(true)
    expect(isPaidPlan(s('past_due', 100))).toBe(true)
    expect(isPaidPlan(s('grace', 100))).toBe(true)
    expect(isPaidPlan(s('trialing', 100))).toBe(false)
    expect(isPaidPlan(s('suspended', 100))).toBe(false)
    expect(isPaidPlan(s('active', 0))).toBe(false)
    expect(isPaidPlan(undefined)).toBeNull()
  })
})
