import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { fakeApi, renderAt, type Handler } from '../modules/payments/test/harness'
import { errorTrail } from '../app/errorTrail'
import { FeedbackUpdates } from './FeedbackUpdates'

// D-1127: the tester sees Owletly's acknowledgement and every status change of their reports in the console.

const report = (over: object) => ({
  id: 'f1',
  user_id: 'u1',
  user_name: 'Rahim',
  user_email: 'rahim@test',
  kind: 'bug',
  severity: 'high',
  text: 'bKash charged the shopper twice\n\n(screen 1280x720)',
  page_url: '/sales/orders/1',
  app: 'console',
  app_version: 'v0.7.0',
  locale: 'en',
  status: 'triaged',
  bug_ref: '',
  triage_note: '',
  has_screenshot: false,
  created_at: '2026-12-11T04:00:00Z',
  updated_at: '2026-12-11T04:00:00Z',
  ...over,
})

function api(items: object[]) {
  let seen = false
  const handlers: Handler[] = [
    ({ path, method }) =>
      path === '/v1/notify/feedback' && method === 'GET'
        ? { body: { data: items.map((i) => (seen ? { ...i, update: { ...(i as { update?: object }).update, unread: false } } : i)), next_cursor: null } }
        : undefined,
    ({ path, method }) => {
      if (path !== '/v1/notify/feedback/seen' || method !== 'POST') return undefined
      seen = true
      return { body: { seen: 2 } }
    },
  ]
  return fakeApi(handlers)
}

describe('<FeedbackUpdates>', () => {
  it('counts the unread updates, shows each report with Owletly’s answer and marks them read when opened', async () => {
    const user = userEvent.setup()
    const core = api([
      report({ update: { code: 'released', message: 'The fix is live in v0.7.2. Reload Owletly to get it.', at: '2026-12-11T06:00:00Z', unread: true }, status: 'released', released_in: 'v0.7.2' }),
      report({ id: 'f2', text: 'Please add bulk labels', kind: 'idea', status: 'triaged', update: { code: 'received', message: 'Thanks for the idea. It is on the owlKEEPER team’s list for Orders and sales.', at: '2026-12-11T05:00:00Z', unread: true } }),
      report({ id: 'f3', text: 'Old one', status: 'in_progress', update: { code: 'in_progress', message: 'The owlERP team is working on your report.', at: '2026-12-10T05:00:00Z', unread: false } }),
    ])
    renderAt(<FeedbackUpdates />, { path: '/', client: core.client, roles: ['sales'] })
    const button = await screen.findByRole('button', { name: 'Your reports: 2 new updates' })
    await user.click(button)
    const drawer = await screen.findByRole('dialog', { name: 'Your reports' })
    expect(within(drawer).getByText(/The fix is live in v0.7.2/)).toBeInTheDocument()
    expect(within(drawer).getByText('Released')).toBeInTheDocument()
    expect(within(drawer).getByText('bKash charged the shopper twice')).toBeInTheDocument() // the dialog's screen size is not shown
    expect(within(drawer).getAllByText('New:')).toHaveLength(2)
    await waitFor(() => expect(core.calls.filter((c) => c.path === '/v1/notify/feedback/seen')).toHaveLength(1))
    expect(await screen.findByRole('button', { name: 'Your reports' })).toBeInTheDocument()
  })

  it('stays out of the way until the person has sent a report', async () => {
    const core = api([])
    renderAt(<FeedbackUpdates />, { path: '/', client: core.client, roles: ['owner'] })
    await waitFor(() => expect(core.calls.some((c) => c.path.startsWith('/v1/notify/feedback'))).toBe(true))
    expect(screen.queryByRole('button', { name: /Your reports/ })).toBeNull()
  })
})

describe('the console’s error trail', () => {
  it('is the SDK ring the API client reports into (codes and paths only)', () => {
    errorTrail.clear()
    errorTrail.record({ kind: 'api', status: 500, route: '/v1/sales/orders/1' })
    expect(errorTrail.recent()).toEqual([expect.objectContaining({ kind: 'api', status: 500, route: '/v1/sales/orders/1' })])
    errorTrail.clear()
  })
})
