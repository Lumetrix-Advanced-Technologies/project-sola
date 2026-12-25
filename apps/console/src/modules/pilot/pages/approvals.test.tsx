import { beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { PilotApprovals, PilotApprovalView, PilotProposal } from '@owletly/sdk/modules/pilot'
import { fakeApi, me, renderAt, type Handler } from '../../connect/test/harness'
import { Component as Approvals } from './Approvals'

const OWNER = { roles: ['owner'], permissions: ['*'] }
const ACCOUNTANT = { roles: ['accountant'], permissions: ['books.*', '*.read'] }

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
  status: 'awaiting_approval',
  mode: 'approve',
  outcome: 'approve',
  dry_run: false,
  two_step: false,
  reasons: [],
  policy_version: 1,
  replayed: false,
  attempts: 0,
  version: 1,
  created_at: '2026-12-25T04:00:00Z',
  updated_at: '2026-12-25T04:00:00Z',
  ...over,
})

const approval = (over: Partial<PilotApprovalView> = {}): PilotApprovalView => ({
  id: 'a1',
  proposal_id: 'p1',
  action: 'sales.order.confirm',
  title: 'Confirm an order',
  branch_id: null,
  money_out: false,
  two_step: false,
  amount_minor: 240000,
  currency: 'BDT',
  status: 'pending',
  expires_at: '2026-12-26T04:00:00Z',
  version: 1,
  created_at: '2026-12-25T04:00:00Z',
  updated_at: '2026-12-25T04:00:00Z',
  proposal: proposal(),
  caller_can_decide: true,
  ...over,
})

const inbox = (data: PilotApprovalView[], over: Partial<PilotApprovals> = {}): PilotApprovals => ({
  data,
  pending: data.filter((a) => a.status === 'pending').length,
  enabled: true,
  ttl_hours: 24,
  ...over,
})

function api(who: { roles: string[]; permissions: string[] }, handlers: Handler[]) {
  return fakeApi([
    ...handlers,
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...who, pack: 'BD' }) } : undefined),
    // one page of the review queue, and its whole count in `total` (the SDK keeps the envelope's fields, BUG-1414)
    ({ path }) => (path === '/v1/shield/verifications' ? { body: { data: [{ id: 'v1' }], next_cursor: 'n2', total: 3 } } : undefined),
    ({ path }) => (path === '/v1/connect/mcp/confirmations' ? { body: { data: [{ id: 'mc1' }] } } : undefined),
    ({ path }) => (path === '/v1/connect/last-unit' ? { body: { data: [] } } : undefined),
  ])
}

beforeEach(() => window.localStorage.clear())

describe('Autopilot approvals', () => {
  it('approves and rejects (with a reason) what waits, in Bangla for a Bangladeshi workspace, and lists the other queues', async () => {
    let decided = false
    const { client, calls } = api(OWNER, [
      ({ path, url }) =>
        path === '/v1/pilot/approvals' && url.searchParams.get('status') === 'pending'
          ? { body: inbox(decided ? [] : [approval(), approval({ id: 'a2', proposal_id: 'p2', proposal: proposal({ id: 'p2' }) })]) }
          : undefined,
      ({ path, method }) => {
        if (method !== 'POST') return undefined
        if (path === '/v1/pilot/approvals/a1/approve') return { body: approval({ status: 'approved' }) }
        if (path === '/v1/pilot/approvals/a2/reject') {
          decided = true
          return { body: approval({ id: 'a2', status: 'rejected' }) }
        }
        return undefined
      },
    ])
    const user = userEvent.setup()
    renderAt(<Approvals />, { path: '/pilot/approvals', client, roles: OWNER.roles })
    expect(await screen.findByRole('heading', { name: 'অনুমোদন', level: 1 })).toBeInTheDocument()
    const items = within(await screen.findByRole('list', { name: 'অনুমোদন' })).getAllByRole('listitem')
    expect(items).toHaveLength(2)
    expect(within(items[0]!).getByText('অর্ডার নিশ্চিত করা')).toBeInTheDocument()
    expect(within(items[0]!).getByText('৳২,৪০০')).toBeInTheDocument()

    await user.click(within(items[0]!).getByRole('button', { name: 'অনুমোদন' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/v1/pilot/approvals/a1/approve')).toBe(true))
    expect(calls.find((c) => c.path === '/v1/pilot/approvals/a1/approve')?.body).toBeUndefined()

    await user.click(within(items[1]!).getByRole('button', { name: 'বাতিল' }))
    await user.type(screen.getByLabelText('কেন (ঐচ্ছিক, অডিট লগে থাকবে)'), 'customer cancelled')
    await user.click(screen.getByRole('button', { name: 'বাতিল করুন' }))
    await waitFor(() => expect(calls.find((c) => c.path === '/v1/pilot/approvals/a2/reject')?.body).toEqual({ reason: 'customer cancelled' }))
    expect(await screen.findByText('আপনার জন্য কিছু অপেক্ষায় নেই')).toBeInTheDocument()

    // the other queues, read only, with links to their own pages
    const others = screen.getByRole('region', { name: 'মানুষের অপেক্ষায় আরও যা আছে' })
    expect(within(others).getByRole('link', { name: /যাচাইয়ের জন্য আটকে থাকা অর্ডার/ })).toHaveAttribute('href', '/shield/verification?tab=review')
    expect(await within(others).findByText('৩টি অপেক্ষায়')).toBeInTheDocument()
    expect(within(others).getByRole('link', { name: /আপনার সীমার বেশি সহকারীর অর্ডার/ })).toHaveAttribute('href', '/developer/mcp')
    expect(within(others).getByRole('link', { name: /শেষ ইউনিটের সিদ্ধান্ত/ })).toHaveAttribute('href', '/apps/last-unit')
  })

  it('says why the caller cannot decide: money out needs two-step login (reject still works), a missing permission blocks both', async () => {
    window.localStorage.setItem('owletly.console.pilot.lang', 'en')
    const { client } = api(ACCOUNTANT, [
      ({ path }) =>
        path === '/v1/pilot/approvals'
          ? {
              body: inbox([
                approval({ money_out: true, two_step: true, action: 'stock.purchase_order.send', title: 'Send a draft purchase order', amount_minor: null,
                  currency: null, caller_can_decide: false, blocked: 'mfa_required' }),
                approval({ id: 'a2', caller_can_decide: false, blocked: 'permission_denied', permission: 'pilot.approve' }),
              ]),
            }
          : undefined,
    ])
    renderAt(<Approvals />, { path: '/pilot/approvals?approval=a1', client, roles: ACCOUNTANT.roles })
    const items = within(await screen.findByRole('list', { name: 'Approvals' })).getAllByRole('listitem')
    expect(within(items[0]!).getByText('Money out')).toBeInTheDocument()
    expect(within(items[0]!).getByText('Two-step login')).toBeInTheDocument()
    expect(within(items[0]!).getByRole('note')).toHaveTextContent(/sign in with two-step login to approve it/)
    expect(within(items[0]!).getByRole('button', { name: 'Approve' })).toBeDisabled()
    expect(within(items[0]!).getByRole('button', { name: 'Reject' })).toBeEnabled()
    expect(within(items[1]!).getByRole('note')).toHaveTextContent(/do not have this permission/)
    expect(within(items[1]!).getByRole('button', { name: 'Approve' })).toBeDisabled()
    expect(within(items[1]!).getByRole('button', { name: 'Reject' })).toBeDisabled()
    // the tabs of the Autopilot pages
    expect(screen.getByRole('link', { name: 'Policies' })).toHaveAttribute('href', '/pilot/policies')
    expect(screen.getByRole('link', { name: 'Approvals' })).toHaveAttribute('href', '/pilot/approvals')
  })

  it('shows the decided ones with who decided and how', async () => {
    window.localStorage.setItem('owletly.console.pilot.lang', 'en')
    const { client } = api(OWNER, [
      ({ path, url }) =>
        path === '/v1/pilot/approvals' && url.searchParams.get('status') === 'all'
          ? {
              body: inbox([
                approval({ status: 'approved', decided_by_name: 'Nusrat', decided_via: 'link', decided_at: '2026-12-25T05:00:00Z', caller_can_decide: false,
                  blocked: 'decided' }),
                approval({ id: 'a2', status: 'expired', decided_via: 'expiry', decided_at: '2026-12-26T04:00:00Z', caller_can_decide: false, blocked: 'decided',
                  proposal: proposal({ id: 'p2', status: 'expired', reasons: ['approval_expired'] }) }),
                approval({ id: 'a3' }),
              ]),
            }
          : path === '/v1/pilot/approvals'
            ? { body: inbox([]) }
            : undefined,
    ])
    const user = userEvent.setup()
    renderAt(<Approvals />, { path: '/pilot/approvals', client, roles: OWNER.roles })
    expect(await screen.findByText('Nothing waits for you')).toBeInTheDocument()
    await user.selectOptions(screen.getByLabelText('Show'), 'decided')
    const items = within(await screen.findByRole('list', { name: 'Approvals' })).getAllByRole('listitem')
    expect(items).toHaveLength(2)
    expect(within(items[0]!).getByText('Approved')).toBeInTheDocument()
    expect(within(items[0]!).getByText(/by Nusrat from their link/)).toBeInTheDocument()
    expect(within(items[0]!).queryByRole('button', { name: 'Approve' })).toBeNull()
    expect(within(items[1]!).getByText('nobody answered in time')).toBeInTheDocument()
    expect(within(items[1]!).getByText('nobody approved it in time')).toBeInTheDocument()
  })
})
