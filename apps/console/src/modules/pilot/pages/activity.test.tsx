import { beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { PilotProposal, PilotProposals, PilotShadow } from '@owletly/sdk/modules/pilot'
import { fakeApi, me, renderAt } from '../../connect/test/harness'
import { Component as Activity } from './Activity'

const OWNER = { roles: ['owner'], permissions: ['*'] }

const proposal = (over: Partial<PilotProposal> = {}): PilotProposal => ({
  id: 'p1',
  action: 'sales.order.confirm',
  title: 'Confirm an order',
  money_out: false,
  rule: 'confirm_new_draft',
  dedupe_key: 'o1',
  source_event_id: 'e1',
  source_event_type: 'sales.order.created',
  subject: 'o1',
  branch_id: null,
  input: { order_id: 'o1' },
  amount_minor: 240000,
  currency: 'BDT',
  status: 'executed',
  mode: 'act',
  outcome: 'act',
  dry_run: false,
  two_step: false,
  reasons: [],
  policy_version: 2,
  http_status: 200,
  replayed: false,
  attempts: 1,
  version: 3,
  created_at: '2026-12-25T04:00:00Z',
  updated_at: '2026-12-25T04:00:05Z',
  ...over,
})

const page = (data: PilotProposal[], over: Partial<PilotProposals> = {}): PilotProposals => ({
  data,
  next_before: null,
  enabled: true,
  rules: [],
  ...over,
})

function api(first: PilotProposals, older?: PilotProposals) {
  return fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack: 'BD' }) } : undefined),
    ({ path, url }) => {
      if (path !== '/v1/pilot/proposals') return undefined
      if (url.searchParams.get('before')) return { body: older ?? page([]) }
      if (url.searchParams.get('status') === 'failed') return { body: page(first.data.filter((p) => p.status === 'failed')) }
      return { body: first }
    },
  ])
}

beforeEach(() => window.localStorage.clear())

describe('Autopilot activity', () => {
  it('lists what the autopilot proposed and what became of it, in Bangla for a Bangladeshi workspace', async () => {
    const { client } = api(
      page([
        proposal(),
        proposal({ id: 'p2', status: 'dry_run', mode: 'dry_run', outcome: 'approve', dry_run: true, reasons: ['plan_without_act'] }),
        proposal({ id: 'p3', action: 'closer.conversation.reply', title: 'Reply in chat', status: 'failed', amount_minor: null, currency: null,
          http_status: 404, error: { status: 404, code: 'not_found', message: 'conversation not found' } }),
      ]),
    )
    renderAt(<Activity />, { path: '/pilot/activity', client, roles: OWNER.roles })
    expect(await screen.findByRole('heading', { name: 'অটোপাইলটের কাজের খতিয়ান' })).toBeInTheDocument()
    const items = within(screen.getByRole('list', { name: 'অটোপাইলটের কাজের খতিয়ান' })).getAllByRole('listitem')
    expect(items).toHaveLength(3)
    expect(within(items[0]!).getByText('অর্ডার নিশ্চিত করা')).toBeInTheDocument()
    expect(within(items[0]!).getByText('হয়েছে')).toBeInTheDocument()
    expect(within(items[0]!).getByText('৳২,৪০০')).toBeInTheDocument()
    expect(within(items[1]!).getByText('মহড়া: আসলে হলে অনুমোদন চাইত')).toBeInTheDocument()
    expect(within(items[1]!).getByText('আপনার প্ল্যানে আগে জিজ্ঞেস করে')).toBeInTheDocument()
    expect(within(items[2]!).getByText('ব্যর্থ')).toBeInTheDocument()
    expect(within(items[2]!).getByRole('note')).toHaveTextContent('conversation not found (৪০৪)')
    expect(within(items[2]!).getByText('পরিমাণ নেই')).toBeInTheDocument()
  })

  it('filters by status, pages to older proposals, and says when there is nothing yet', async () => {
    window.localStorage.setItem('owletly.console.pilot.lang', 'en')
    const { client, calls } = api(
      page([proposal(), proposal({ id: 'p3', status: 'failed', http_status: 409, error: { status: 409, code: 'not_draft', message: 'the order is not a draft' } })], {
        next_before: '2026-12-25T04:00:00Z,p3',
      }),
      page([proposal({ id: 'p9', status: 'suggested', mode: 'suggest', outcome: 'suggest' })]),
    )
    const user = userEvent.setup()
    renderAt(<Activity />, { path: '/pilot/activity', client, roles: OWNER.roles })
    expect(await screen.findByRole('heading', { name: 'Autopilot activity' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Policies' })).toHaveAttribute('href', '/pilot/policies')
    await user.click(await screen.findByRole('button', { name: 'Older' }))
    await waitFor(() => expect(within(screen.getByRole('list', { name: 'Autopilot activity' })).getByText('Suggested')).toBeInTheDocument())
    expect(calls.some((c) => c.path.includes('before=2026-12-25T04%3A00%3A00Z%2Cp3'))).toBe(true)
    await user.click(screen.getByRole('button', { name: 'Newest' }))
    await user.selectOptions(screen.getByLabelText('Show'), 'failed')
    await waitFor(() => expect(screen.getAllByRole('listitem')).toHaveLength(1))
    expect(screen.getByRole('note')).toHaveTextContent('the order is not a draft (409)')
    expect(calls.some((c) => c.path === '/v1/pilot/proposals?limit=50&status=failed')).toBe(true)
  })

  it('shows an empty state and that the autopilot is off', async () => {
    window.localStorage.setItem('owletly.console.pilot.lang', 'en')
    const { client } = api(page([], { enabled: false }))
    renderAt(<Activity />, { path: '/pilot/activity', client, roles: OWNER.roles })
    expect(await screen.findByText('Nothing yet')).toBeInTheDocument()
    expect(screen.getByText(/switched off: it proposes nothing/)).toBeInTheDocument()
  })
})

describe('Autopilot dry run (C6)', () => {
  it('shows the shadow log: what it would have done per action, how often and for how much', async () => {
    window.localStorage.setItem('owletly.console.pilot.lang', 'en')
    const shadow: PilotShadow = {
      days: 7, since: '2026-12-18T04:00:00Z', currency: 'BDT', items: [],
      actions: [{ action: 'sales.order.confirm', title: 'Confirm an order', money_out: false, mode: 'dry_run', dry_run_days: 3, act_ready: false, total: 5,
        would_have: { act: { count: 4, amount_minor: 480000, largest_minor: 120000 }, refused: { count: 1, amount_minor: 360000, largest_minor: 360000 } } }],
    }
    const { client } = fakeApi([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack: 'BD' }) } : undefined),
      ({ path }) => (path === '/v1/pilot/shadow' ? { body: shadow } : undefined),
      ({ path }) => (path === '/v1/pilot/proposals' ? { body: page([proposal({ status: 'dry_run', dry_run: true, would_have: 'act' })]) } : undefined),
    ])
    renderAt(<Activity />, { path: '/pilot/activity', client, roles: OWNER.roles })
    const log = await screen.findByRole('region', { name: 'Dry run, the last seven days' })
    expect(within(log).getByText('Confirm an order')).toBeInTheDocument()
    expect(within(log).getByText('3 of 7 dry-run days')).toBeInTheDocument()
    expect(within(log).getByText('4 × done it, ৳4,800 · 1 × not done it (a limit), ৳3,600')).toBeInTheDocument()
  })
})
