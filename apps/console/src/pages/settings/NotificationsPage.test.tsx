import { beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { NotificationPreferences } from '@owletly/sdk/modules/notify'
import { fakeApi, me, renderAt } from '../../modules/payments/test/harness'
import { Component as Notifications } from './NotificationsPage'

const prefs = (over: Partial<NotificationPreferences> = {}): NotificationPreferences => ({
  email: { alerts: true, billing: true, privacy: true, feedback: true },
  sms: { alerts: false, billing: false },
  sms_phone: '',
  quiet_hours: { enabled: true, start: '', end: '', email: false },
  urgent_bypass: true,
  locale: '',
  sms_available: true,
  categories: ['alerts', 'billing', 'privacy', 'feedback'],
  ...over,
})

beforeEach(() => window.localStorage.clear())

describe('Settings → Notifications (BUG-1428)', () => {
  it('verifies a phone by its texted code, then switches SMS alerts on (English)', async () => {
    let current = prefs()
    const { client, calls } = fakeApi([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ roles: ['owner'], permissions: ['*'], pack: 'INTL' }) } : undefined),
      ({ path, method, body }) => {
        if (path !== '/v1/notify/preferences') return undefined
        if (method === 'PUT') {
          const b = body as { sms?: { alerts?: boolean } }
          current = { ...current, sms: { ...current.sms, ...b.sms } }
        }
        return { body: current }
      },
      ({ path }) =>
        path === '/v1/notify/preferences/phone' ? { body: { pending_phone: '+880******123', expires_at: '2026-12-25T10:10:00Z', channel: 'sms', simulated: true } } : undefined,
      ({ path }) => {
        if (path !== '/v1/notify/preferences/phone/verify') return undefined
        current = { ...current, sms_phone: '+8801711000123', sms_phone_verified_at: '2026-12-25T10:01:00Z' }
        return { body: current }
      },
    ])
    const user = userEvent.setup()
    renderAt(<Notifications />, { path: '/settings/notifications', client, roles: ['owner'] })
    expect(await screen.findByRole('heading', { name: 'Notifications', level: 1 })).toBeInTheDocument()
    // SMS alerts wait for a verified number
    expect(await screen.findByRole('switch', { name: 'SMS alerts' })).toBeDisabled()

    await user.type(screen.getByLabelText('Mobile number'), '01711000123')
    await user.click(screen.getByRole('button', { name: 'Text me a code' }))
    expect(await screen.findByText(/We texted a code to \+880\*\*\*\*\*\*123/)).toBeInTheDocument()
    expect(calls.find((c) => c.path === '/v1/notify/preferences/phone')?.body).toEqual({ phone: '01711000123', locale: 'en' })

    await user.type(screen.getByLabelText('6-digit code'), '424242')
    await user.click(screen.getByRole('button', { name: 'Verify the number' }))
    expect(await screen.findByText('Verified: +8801711000123')).toBeInTheDocument()
    expect(calls.find((c) => c.path === '/v1/notify/preferences/phone/verify')?.body).toEqual({ code: '424242' })

    const alerts = screen.getByRole('switch', { name: 'SMS alerts' })
    await waitFor(() => expect(alerts).toBeEnabled())
    await user.click(alerts)
    await waitFor(() => expect(calls.some((c) => c.method === 'PUT' && c.path === '/v1/notify/preferences')).toBe(true))
    expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ sms: { alerts: true } })
    await waitFor(() => expect(screen.getByRole('switch', { name: 'SMS alerts' })).toHaveAttribute('aria-checked', 'true'))
  })

  it('speaks Bangla for a Bangladeshi workspace, says why a code failed, and switches an email category off', async () => {
    let current = prefs({ quiet_hours: { enabled: true, start: '22:00', end: '08:00', email: false } })
    const { client, calls } = fakeApi([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ roles: ['admin'], permissions: ['*'], pack: 'BD' }) } : undefined),
      ({ path, method, body }) => {
        if (path !== '/v1/notify/preferences') return undefined
        if (method === 'PUT') current = { ...current, email: { ...current.email, ...(body as { email: object }).email } }
        return { body: current }
      },
      ({ path }) =>
        path === '/v1/notify/preferences/phone' ? { body: { pending_phone: '+880******123', expires_at: '2026-12-25T10:10:00Z', channel: 'sms', simulated: false } } : undefined,
      ({ path }) =>
        path === '/v1/notify/preferences/phone/verify'
          ? { status: 400, body: { type: 'about:blank', title: 'Bad Request', status: 400, code: 'invalid_code' } }
          : undefined,
    ])
    const user = userEvent.setup()
    renderAt(<Notifications />, { path: '/settings/notifications', client, roles: ['admin'] })
    expect(await screen.findByRole('heading', { name: 'নোটিফিকেশন', level: 1 })).toBeInTheDocument()
    expect(screen.getByLabelText('শুরু')).toHaveValue('22:00')

    await user.click(screen.getByRole('switch', { name: 'বিলিং' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ email: { billing: false } }))

    await user.type(screen.getByLabelText('মোবাইল নম্বর'), '01711000123')
    await user.click(screen.getByRole('button', { name: 'কোড পাঠান' }))
    await user.type(await screen.findByLabelText('৬ অঙ্কের কোড'), '111111')
    await user.click(screen.getByRole('button', { name: 'নম্বর যাচাই করুন' }))
    expect(await screen.findByText('কোডটি কাজ করেনি। সবশেষে পাঠানো কোডটি দিন।')).toBeInTheDocument()

    // the person may read it in English instead
    await user.click(within(screen.getByRole('radiogroup', { name: 'এই পাতার ভাষা' })).getByRole('radio', { name: 'English' }))
    expect(await screen.findByRole('heading', { name: 'Notifications', level: 1 })).toBeInTheDocument()
  })
})
