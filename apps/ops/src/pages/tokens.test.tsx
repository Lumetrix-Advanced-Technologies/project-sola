import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { TenantDetail } from '@owletly/sdk/modules/ops'
import { actionCalls, fakeCore, opsAction, opsMe, problem, renderOps, stubDialogs } from '../test/alphaHarness'
import { TokensPanel } from './tenant/TokensPanel'
import { BillingDeskPage } from './billing/BillingDeskPage'
import { TokenRevenueSection } from '../components/TokenRevenueSection'
import { conversationOf, type TokenStatementResult } from '../lib/tokens'

const TID = '01a23fac-20e0-75a0-95ff-467ed45a9cf0'
const OTHER = '01a23fac-20e0-75a0-95ff-467ed45a9cf1'
const tenant = { id: TID, slug: 'dhaka-threads', name: 'Dhaka Threads Ltd.' } as unknown as TenantDetail
const RUN = ['ops.action.run', 'ops.tenant.read', 'ops.audit.read']

beforeEach(stubDialogs)
afterEach(() => vi.unstubAllGlobals())

const statement: TokenStatementResult = {
  statement: {
    from: '2026-11-11T00:00:00Z',
    to: '2026-12-11T00:00:00Z',
    balance: { mode: 'shadow', available: 101_200, left: 101_200, held: 30, debt: 0, allowance: 100_000, low_at: 20_000, low: false, empty: false },
    rows: [
      { id: 'l1', at: '2026-12-10T05:00:00Z', kind: 'consume', action: 'ai_chat', action_id: 'w1', tokens: -15, value_minor: 0, actor: 'system', source: 'grant' },
      { id: 'l2', at: '2026-12-01T00:00:00Z', kind: 'grant', tokens: 100_000, value_minor: 0, actor: 'user:op1 ops@owletly.com', source: 'grant', reason: 'Alpha month' },
    ],
  },
  tiers: [{ product: 'keeper', product_name: 'owlKEEPER', tier: 'keeper', tier_name: 'Keeper', kind: 'plan', quantity: 1, source: 'alpha', tokens_per_period: 16_500 }],
  buckets: [
    { id: 'b1', source: 'grant', grant_kind: 'alpha', reason: 'Alpha month', tokens_granted: 100_000, tokens_left: 99_985, value_minor: 0, value_left_minor: 0, expires_at: '2027-03-01T00:00:00Z', state: 'open', created_at: '2026-12-01T00:00:00Z' },
    { id: 'b2', source: 'pack', pack: 'pack_1k', tokens_granted: 1_000, tokens_left: 1_000, value_minor: 9_524, value_left_minor: 9_524, currency: 'BDT', expires_at: '2027-12-01T00:00:00Z', state: 'open', created_at: '2026-12-02T00:00:00Z' },
  ],
}

const waiting = [
  { id: 'g1', tenant_id: TID, tokens: 80_000, kind: 'compensation', reason: 'Inbox down two days', status: 'pending', requested_by: 'user:op2 ana@owletly.com', requested_at: '2026-12-11T05:00:00Z' },
  { id: 'g2', tenant_id: OTHER, tokens: 60_000, kind: 'pilot', reason: 'Pilot shop', status: 'pending', requested_by: 'user:op2 ana@owletly.com', requested_at: '2026-12-11T04:00:00Z' },
]

describe('ops → tenant → Action tokens', () => {
  it('reads the workspace’s balance, tiers, buckets and ledger through billing’s audited statement action', async () => {
    const core = fakeCore([opsMe(RUN), opsAction('billing.token_statement', statement), opsAction('billing.list_token_grants', [])])
    renderOps(<TokensPanel t={tenant} />, { core, path: '/tenants/t1' })
    expect(await screen.findByText('1,01,200')).toBeInTheDocument()
    expect(screen.getByText('Shadow (counted, never refused)')).toBeInTheDocument()
    expect(screen.getByText(/owlKEEPER · Keeper \(16,500 a month\)/)).toBeInTheDocument()
    const run = actionCalls(core.calls, 'billing.token_statement')[0]!
    expect(run.body).toMatchObject({ tenant_id: TID, input: { limit: 200 } })
    const buckets = screen.getByRole('table', { name: 'Token buckets' })
    // a paid pack is refunded, never adjusted
    expect(within(buckets).getByRole('button', { name: 'Adjust Pack · pack_1k' })).toBeDisabled()
    expect(within(buckets).getByRole('button', { name: 'Adjust Ops grant · alpha' })).toBeEnabled()
    const ledger = screen.getByRole('table', { name: 'Token ledger' })
    expect(within(ledger).getByText('+1,00,000')).toBeInTheDocument()
    expect(within(ledger).getByText('Alpha month')).toBeInTheDocument()
  })

  it('grants tokens with a kind and a reason; above the threshold the grant waits for a second operator', async () => {
    const user = userEvent.setup()
    const core = fakeCore([
      opsMe(RUN),
      opsAction('billing.token_statement', statement),
      opsAction('billing.list_token_grants', []),
      opsAction('billing.grant_tokens', (b: { input: { tokens: number } }) => (b.input.tokens > 50_000 ? { status: 'pending_approval', request: { id: 'g9' } } : { status: 'granted', bucket: { id: 'b9' } })),
    ])
    renderOps(<TokensPanel t={tenant} />, { core, path: '/tenants/t1' })
    await user.click(await screen.findByRole('button', { name: 'Grant tokens' }))
    const dlg = await screen.findByRole('dialog', { name: 'Grant action tokens to Dhaka Threads Ltd.' })
    await user.click(within(dlg).getByRole('button', { name: 'Grant tokens' }))
    expect(await within(dlg).findByText('Tokens: a whole number of at least 1.')).toBeInTheDocument()
    await user.type(within(dlg).getByLabelText(/^Tokens/), '80000')
    expect(within(dlg).getByText(/a second operator approves it/)).toBeInTheDocument()
    await user.selectOptions(within(dlg).getByLabelText(/^Why/), 'compensation')
    await user.type(within(dlg).getByLabelText(/^Reason/), 'Inbox down two days')
    await user.click(within(dlg).getByRole('button', { name: 'Grant tokens' }))
    await waitFor(() => expect(actionCalls(core.calls, 'billing.grant_tokens')).toHaveLength(1))
    expect(actionCalls(core.calls, 'billing.grant_tokens')[0]!.body).toMatchObject({ tenant_id: TID, input: { tokens: 80_000, kind: 'compensation', reason: 'Inbox down two days' }, reason: 'Inbox down two days' })
    expect(await screen.findByText('Waiting for a second operator')).toBeInTheDocument()
  })

  // 2026-12-12: a customer conversation is billed as an auto-reply or an AI chat (the higher type, never both); the
  // ledger rows say which, and the row that charged an upgrade's difference says so
  it('labels each customer conversation’s rows with what it is billed as, and marks an upgrade’s difference', async () => {
    const conv: TokenStatementResult = {
      ...statement,
      statement: {
        ...statement.statement,
        rows: [
          { id: 'u2', at: '2026-12-12T04:05:00Z', kind: 'consume', action: 'ai_chat', action_id: 'msg:x', tokens: -12, value_minor: 0, actor: 'system', source: 'grant', billed: 'ai_chat', upgrade: true, reason: 'upgrade from auto_reply' },
          { id: 'u1', at: '2026-12-12T04:00:00Z', kind: 'consume', action: 'auto_reply', action_id: 'msg:x', tokens: -3, value_minor: 0, actor: 'system', source: 'grant', billed: 'ai_chat' },
          { id: 'a1', at: '2026-12-12T03:00:00Z', kind: 'consume', action: 'auto_reply', action_id: 'msg:y', tokens: -3, value_minor: 0, actor: 'system', source: 'grant', billed: 'auto_reply' },
          ...statement.statement.rows,
        ],
      },
    }
    const core = fakeCore([opsMe(RUN), opsAction('billing.token_statement', conv), opsAction('billing.list_token_grants', [])])
    renderOps(<TokensPanel t={tenant} />, { core, path: '/tenants/t1' })
    const ledger = await screen.findByRole('table', { name: 'Token ledger' })
    const rows = within(ledger).getAllByRole('row').slice(1)
    expect(within(rows[0]!).getByText('AI chat')).toBeInTheDocument()
    expect(within(rows[0]!).getByText('Upgrade: difference only')).toBeInTheDocument()
    expect(within(rows[1]!).getByText('AI chat')).toBeInTheDocument()
    expect(within(rows[1]!).queryByText(/Upgrade/)).toBeNull()
    expect(within(rows[2]!).getByText('Auto-reply')).toBeInTheDocument()
    // rows that are not a conversation's carry no label
    expect(within(rows[4]!).queryByText(/^(AI chat|Auto-reply)$/)).toBeNull()
    expect(conversationOf({ action: 'ai_chat', reason: 'upgrade from auto_reply' })).toEqual({ label: 'AI chat', upgrade: true })
    expect(conversationOf({ action: 'shield_full_check' })).toBeNull()
  })

  it('adjusts a grant bucket as a confirmed, reasoned correction that never goes below zero', async () => {
    const user = userEvent.setup()
    const core = fakeCore([opsMe(RUN), opsAction('billing.token_statement', statement), opsAction('billing.list_token_grants', []), opsAction('billing.adjust_tokens', { bucket: {}, balance: {} })])
    renderOps(<TokensPanel t={tenant} />, { core, path: '/tenants/t1' })
    await user.click(await screen.findByRole('button', { name: 'Adjust Ops grant · alpha' }))
    const dlg = await screen.findByRole('dialog', { name: 'Adjust Ops grant · alpha' })
    await user.type(within(dlg).getByLabelText(/^Tokens/), '-200000')
    await user.type(within(dlg).getByLabelText(/^Reason/), 'Granted twice')
    await user.click(within(dlg).getByRole('button', { name: 'Adjust' }))
    expect(await within(dlg).findByText(/never takes a bucket below zero/)).toBeInTheDocument()
    await user.clear(within(dlg).getByLabelText(/^Tokens/))
    await user.type(within(dlg).getByLabelText(/^Tokens/), '-50000')
    await user.click(within(dlg).getByRole('button', { name: 'Adjust' }))
    await waitFor(() => expect(actionCalls(core.calls, 'billing.adjust_tokens')).toHaveLength(1))
    expect(actionCalls(core.calls, 'billing.adjust_tokens')[0]!.body).toMatchObject({ tenant_id: TID, confirm: true, input: { bucket_id: 'b1', tokens: -50_000, reason: 'Granted twice' } })
  })

  it('shows this workspace’s grants waiting for a second operator and approves one; the requester is refused by billing', async () => {
    const user = userEvent.setup()
    const core = fakeCore([opsMe(RUN), opsAction('billing.token_statement', statement), opsAction('billing.list_token_grants', waiting), opsAction('billing.approve_token_grant', { status: 'granted' })])
    renderOps(<TokensPanel t={tenant} />, { core, path: '/tenants/t1' })
    const box = await screen.findByRole('region', { name: 'Grants waiting for a second operator' })
    expect(within(box).getByText(/80,000 tokens · Compensation for a fault/)).toBeInTheDocument()
    expect(within(box).queryByText(/Pilot shop/)).toBeNull() // another workspace's
    await user.click(within(box).getByRole('button', { name: 'Approve' }))
    const dlg = await screen.findByRole('dialog', { name: 'Approve this grant?' })
    await user.click(within(dlg).getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(actionCalls(core.calls, 'billing.approve_token_grant')).toHaveLength(1))
    expect(actionCalls(core.calls, 'billing.approve_token_grant')[0]!.body).toMatchObject({ tenant_id: TID, input: { request_id: 'g1', decision: 'approve' } })
  })

  it('an operator without action rights reads but cannot grant or adjust', async () => {
    const core = fakeCore([opsMe(['ops.tenant.read']), opsAction('billing.token_statement', statement)])
    renderOps(<TokensPanel t={tenant} />, { core, path: '/tenants/t1' })
    expect(await screen.findByText('1,01,200')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Grant tokens' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Adjust Ops grant · alpha' })).toBeDisabled()
  })
})

describe('ops → Billing desk → Token grants', () => {
  it('lists grants waiting across workspaces and tells the requester another operator decides', async () => {
    const user = userEvent.setup()
    const core = fakeCore([opsMe(RUN), opsAction('billing.list_token_grants', waiting), ({ path, method }) => (method === 'POST' && path.endsWith('/actions/billing.approve_token_grant') ? problem(403, 'second_approver_required') : undefined)])
    renderOps(<BillingDeskPage />, { core, path: '/billing?tab=tokens' })
    const list = await screen.findByRole('list', { name: 'Token grants' })
    expect(within(list).getAllByRole('listitem')).toHaveLength(2)
    expect(actionCalls(core.calls, 'billing.list_token_grants')[0]!.body).toMatchObject({ input: { status: 'pending' } })
    await user.click(within(list).getAllByRole('button', { name: 'Reject' })[1]!)
    const dlg = await screen.findByRole('dialog', { name: 'Reject this grant?' })
    await user.click(within(dlg).getByRole('button', { name: 'Reject' }))
    expect(await within(dlg).findByText('You asked for this grant: another operator decides it.')).toBeInTheDocument()
    expect(actionCalls(core.calls, 'billing.approve_token_grant')[0]!.body).toMatchObject({ tenant_id: OTHER, input: { request_id: 'g2', decision: 'reject' } })
  })
})

describe('ops → Revenue → Prepaid action tokens', () => {
  it('shows the liability per currency, the deferred, usage, breakage and refund figures per account, and promotional tokens', () => {
    renderOps(
      <TokenRevenueSection
        tokens={{
          rows: [
            { holder: 'lumetrix', account: 'bkash', currency: 'BDT', deferred_in_minor: 85_714, usage_revenue_minor: 20_000, breakage_minor: 5_000, refunded_minor: 0, liability_minor: 60_714, tokens_sold: 10_000, tokens_used: 2_333, tokens_expired: 583 },
          ],
          promotional: [{ source: 'grant', grant_kind: 'alpha', buckets: 3, tokens: 300_000 }],
          notes: ['Prepaid action tokens are deferred revenue until spent.'],
        }}
      />,
      { core: fakeCore([]), path: '/revenue' },
    )
    expect(screen.getByRole('heading', { name: 'Prepaid action tokens' })).toBeInTheDocument()
    expect(screen.getByText('Liability at period end')).toBeInTheDocument()
    const table = screen.getByRole('table', { name: 'Prepaid tokens by settlement account' })
    expect(within(table).getByRole('rowheader', { name: /Lumetrix · bKash/ })).toBeInTheDocument()
    expect(within(table).getByText('10,000 / 2,333 / 583')).toBeInTheDocument()
    expect(screen.getByText(/Ops grant · Alpha testing: 3,00,000 tokens in 3 buckets/)).toBeInTheDocument()
    expect(screen.getByText('Prepaid action tokens are deferred revenue until spent.')).toBeInTheDocument()
  })
})
