import { describe, expect, it, vi } from 'vitest'
import type { AuditEntry } from '@owletly/sdk/modules/ops'
import { binDigits, daysUntil, dueLabel, needsOperator, parseWithholdingQueue, resolutionInput } from './desk'
import { accountMoves, dismissRequests, minorPlain, settlementActivity } from './connectQueues'
import { feedbackApi, isBugRef, statusLook, triageDiff, triageOrder } from './feedback'
import { bps, changeLine, changeState, parseTaxSchedule, type TaxRateChange } from './taxSchedule'
import { oauthClients, redirectHosts } from './oauthClients'

const NOW = new Date('2026-12-08T06:00:00Z')

describe('the billing desk (P2u withholding, P2c refunds)', () => {
  it('reads billing.withholding_queue; a missing chaser reads as not named', () => {
    const q = parseWithholdingQueue({
      reviews: [{ tenant_id: 't1', workspace: 'dhaka-threads', legal_name: 'Dhaka Threads Ltd.', tax_id: '000123456-0101', bin_valid: true, withholding_review: 'pending' }, 'junk'],
      late_certificates: [{ tenant_id: 't1', invoice_id: 'i1', number: 'OWL-BD-2026-000007', late: true, due_at: '2026-12-01T00:00:00Z' }],
      upcoming_certificates: [],
      chaser: { name: 'Nusrat', email: 'nusrat@owletly.com', named: true },
      certificate_days: 30,
    })
    expect(q.reviews).toHaveLength(1)
    expect(q.late[0]?.number).toBe('OWL-BD-2026-000007')
    expect(q.chaser).toEqual({ name: 'Nusrat', email: 'nusrat@owletly.com', named: true })
    expect(parseWithholdingQueue(null)).toEqual({ reviews: [], late: [], upcoming: [], chaser: { name: '', email: '', named: false }, certificateDays: 30 })
  })

  it('certificate deadlines read in whole days', () => {
    expect(daysUntil('2026-12-13T06:00:00Z', NOW)).toBe(5)
    expect(dueLabel('2026-12-13T06:00:00Z', NOW)).toBe('due in 5 days')
    expect(dueLabel('2026-12-09T05:00:00Z', NOW)).toBe('due today')
    expect(dueLabel('2026-12-07T06:00:00Z', NOW)).toBe('1 day late')
    expect(dueLabel('2026-12-05T06:00:00Z', NOW)).toBe('3 days late')
    expect(binDigits('000123456-0101')).toBe('0001234560101')
  })

  it('a refund needs an operator only when the provider could not make it', () => {
    expect(needsOperator({ status: 'manual_required' })).toBe(true)
    expect(needsOperator({ status: 'failed' })).toBe(true)
    expect(needsOperator({ status: 'pending' })).toBe(false)
    expect(needsOperator({ status: 'refunded' })).toBe(false)
  })

  it('a refund by hand needs its reference; a credit needs the merchant’s written request (P2-09)', () => {
    expect(resolutionInput('r1', 'retry', '', '')).toEqual({ input: { refund_id: 'r1', resolution: 'retry' } })
    expect(resolutionInput('r1', 'refunded', ' ', '')).toEqual({ error: expect.stringContaining('reference') })
    expect(resolutionInput('r1', 'refunded', ' re_123 ', '')).toEqual({ input: { refund_id: 'r1', resolution: 'refunded', reference: 're_123' } })
    expect(resolutionInput('r1', 'credit', '', '')).toEqual({ error: expect.stringContaining('written request') })
    expect(resolutionInput('r1', 'credit', '', 'Email 2026-12-05 "keep it as credit"')).toEqual({
      input: { refund_id: 'r1', resolution: 'credit', written_request_ref: 'Email 2026-12-05 "keep it as credit"' },
    })
  })
})

const entry = (over: Partial<AuditEntry> & Pick<AuditEntry, 'action' | 'at'>): AuditEntry => ({
  id: `${over.action}-${over.resource_id ?? ''}-${over.at}`,
  actor: { type: 'platform_admin', id: 'op', name: 'Ops' },
  tenant_id: 't1',
  resource: 'x',
  resource_id: 'x',
  ...over,
})

describe('connect queues from the audit log (NEW-33, NEW-35, P2h)', () => {
  it('a dismissal request waits until an operator dismisses that order link after it', () => {
    const asked = [
      entry({ action: 'connect.order.dismiss_requested', at: '2026-12-05T09:00:00Z', resource_id: 'ol1', after: { connection_id: 'c1', external_order_id: 'DZ-1', reason: 'Cancelled' } }),
      entry({ action: 'connect.order.dismiss_requested', at: '2026-12-04T09:00:00Z', resource_id: 'ol2', after: { external_order_id: 'DZ-2' } }),
      // asked again after a decision: waits again
      entry({ action: 'connect.order.dismiss_requested', at: '2026-12-06T09:00:00Z', resource_id: 'ol3', after: { external_order_id: 'DZ-3' } }),
      entry({ action: 'connect.order.dismiss_requested', at: '2026-12-01T09:00:00Z', resource_id: 'ol1', after: { external_order_id: 'DZ-1-old' } }),
      entry({ action: 'connect.order.dismiss_requested', at: '2026-12-01T09:00:00Z', resource_id: 'ol4', tenant_id: null }),
    ]
    const done = [
      entry({ action: 'connect.order.import_dismissed', at: '2026-12-04T10:00:00Z', resource_id: 'ol2' }),
      entry({ action: 'connect.order.import_dismissed', at: '2026-12-05T10:00:00Z', resource_id: 'ol3' }),
    ]
    const rows = dismissRequests(asked, done)
    expect(rows.map((r) => r.external_order_id)).toEqual(['DZ-3', 'DZ-1'])
    expect(rows[1]).toMatchObject({ order_link_id: 'ol1', tenant_id: 't1', connection_id: 'c1', reason: 'Cancelled', by: 'Ops' })
  })

  it('account moves: windows opened and moves made, newest first', () => {
    const rows = accountMoves([
      entry({ action: 'connect.connection.account_move_allowed', at: '2026-12-05T00:00:00Z', resource_id: 'c1', after: { until: '2026-12-08T00:00:00Z', reason: 'Sold', account: 'old.myshopify.com' } }),
      entry({ action: 'connect.connection.account_moved', at: '2026-12-06T00:00:00Z', resource_id: 'c1', before: { account: 'old.myshopify.com' }, after: { account: 'new.myshopify.com' } }),
      entry({ action: 'connect.connection.disconnected', at: '2026-12-07T00:00:00Z' }),
    ])
    expect(rows.map((r) => r.kind)).toEqual(['moved', 'allowed'])
    expect(rows[0]).toMatchObject({ from: 'old.myshopify.com', to: 'new.myshopify.com', until: null })
    expect(rows[1]).toMatchObject({ until: '2026-12-08T00:00:00Z', reason: 'Sold', from: 'old.myshopify.com', to: null })
  })

  it('settlement bookings and reconciliation decisions read as one list; fees kept on refunds are an expense', () => {
    const rows = settlementActivity(
      [entry({ action: 'connect.settlement.booked', at: '2026-12-06T07:00:00Z', resource_id: 's1', after: { orders: 1, net_minor: 99050, fees_minor: 950, fees_kept_on_refunds_minor: 0 } })],
      [
        entry({ action: 'connect.reconciliation.ignore', at: '2026-12-06T08:00:00Z', before: { reason: 'unknown_order' }, after: { note: 'Test payout' } }),
        entry({ action: 'connect.reconciliation.created', at: '2026-12-06T09:00:00Z' }),
      ],
    )
    expect(rows.map((r) => r.summary)).toEqual(['Reconciliation item ignored (unknown order)', 'Settlement s1 booked: 1 order'])
    expect(rows[0]?.detail).toBe('Test payout')
    expect(rows[1]?.detail).toBe('net 990.50 · fees 9.50')
    expect(minorPlain(123456789)).toBe('1,234,567.89')
  })
})

describe('the feedback desk (A-19)', () => {
  const item = { status: 'new', assignee: '', bug_ref: '', triage_note: '' }

  it('a triage sends only what changed, the bug number upper-cased; nothing changed is no request', () => {
    expect(triageDiff(item, { status: 'new', assignee: ' ', bug_ref: '', note: '', notify: true })).toBeNull()
    expect(triageDiff(item, { status: 'triaged', assignee: ' Nusrat ', bug_ref: 'bug-0612', note: '', notify: false })).toEqual({ status: 'triaged', assignee: 'Nusrat', bug_ref: 'BUG-0612' })
    expect(triageDiff(item, { status: 'resolved', assignee: '', bug_ref: '', note: 'Fixed in 0.6.1', notify: true })).toEqual({ status: 'resolved', note: 'Fixed in 0.6.1', notify_submitter: true })
  })

  it('bug numbers follow kb/logbook/bugs.md; reports sort blockers and new ones first', () => {
    expect(isBugRef('')).toBe(true)
    expect(isBugRef('BUG-0571')).toBe(true)
    expect(isBugRef(' bug-0571 ')).toBe(true)
    expect(isBugRef('bug-571')).toBe(false)
    expect(isBugRef('BUG-05711')).toBe(false)
    const rows = [
      { severity: 'normal', status: 'new', created_at: '2026-12-02' },
      { severity: 'blocker', status: 'resolved', created_at: '2026-12-01' },
      { severity: 'blocker', status: 'new', created_at: '2026-12-03' },
      { severity: 'low', status: 'triaged', created_at: '2026-12-01' },
      { severity: 'normal', status: 'new', created_at: '2026-12-01' },
    ]
    expect([...rows].sort(triageOrder).map((r) => `${r.severity}/${r.status}/${r.created_at}`)).toEqual([
      'blocker/new/2026-12-03',
      'normal/new/2026-12-01',
      'normal/new/2026-12-02',
      'low/triaged/2026-12-01',
      'blocker/resolved/2026-12-01',
    ])
    expect(statusLook('wont_fix').label).toBe('Won’t fix')
    expect(statusLook('odd').label).toBe('odd')
  })

  // Review 2 (S3): the reason went in an X-Ops-Reason header, and fetch refuses header values outside ISO-8859-1, so a
  // reason with ’ or in Bangla threw before any request. It travels as ?reason= like every other audited ops read.
  it('the access reason travels as ?reason=, so any text the operator types reaches the audit log', async () => {
    const get = vi.fn(async () => ({}))
    await feedbackApi.get({ get } as never, 'f/1', '  tester’s blocker  ')
    expect(get).toHaveBeenCalledWith('/ops/v1/feedback/f%2F1', { query: { reason: 'tester’s blocker' } })
    // a fetch that checks headers as the browser's does (ByteString values only)
    const fetchFn = vi.fn(async (_url: string, init?: RequestInit) => {
      new Headers(init?.headers)
      return new Response(new Blob(['png']), { status: 200 })
    })
    const created = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:x')
    for (const reason of ['tester’s blocker', 'বাগ যাচাই']) {
      expect(await feedbackApi.screenshot({ baseUrl: 'http://api' }, 'tok', 'f1', reason, fetchFn as unknown as typeof fetch)).toBe('blob:x')
      expect(fetchFn).toHaveBeenLastCalledWith(`http://api/ops/v1/feedback/f1/screenshot?reason=${encodeURIComponent(reason)}`, { headers: { Authorization: 'Bearer tok' } })
    }
    expect(feedbackApi.screenshotPath('f1', '')).toBe('/ops/v1/feedback/f1/screenshot')
    created.mockRestore()
    const missing = vi.fn(async () => new Response(null, { status: 404 }))
    await expect(feedbackApi.screenshot({ baseUrl: 'http://api' }, 'tok', 'f1', '', missing as unknown as typeof fetch)).rejects.toThrow('This report has no screenshot.')
  })
})

describe('scheduled tax-rate changes (P2t)', () => {
  const change = (over: Partial<TaxRateChange>): TaxRateChange => ({
    id: 'c1',
    country: 'BD',
    code: 'VAT',
    effective_from: '2027-07-01',
    from_bps: 1500,
    to_bps: 1000,
    source: 'Finance Act 2027',
    created_at: '2026-12-01T00:00:00Z',
    workspaces: 0,
    codes_updated: 0,
    products_updated: 0,
    ...over,
  })

  it('reads the action, newest date first', () => {
    const s = parseTaxSchedule({ changes: [change({ id: 'a', effective_from: '2027-01-01' }), change({ id: 'b' }), { nope: true }], notice_days: 45 })
    expect(s.changes.map((c) => c.id)).toEqual(['b', 'a'])
    expect(s.noticeDays).toBe(45)
    expect(parseTaxSchedule(undefined)).toEqual({ changes: [], noticeDays: 30, undated: [] })
  })

  it('names the overrides that change a rate without an effective date (BUG-0555)', () => {
    expect(parseTaxSchedule({ changes: [], undated: ['BD.VAT5 5% → 4%', 7, null] }).undated).toEqual(['BD.VAT5 5% → 4%'])
  })

  it('a change is scheduled, then its notice is due inside the window, then owners are told, then applied', () => {
    expect(changeState(change({}), 30, NOW)).toBe('scheduled')
    expect(changeState(change({ effective_from: '2027-01-05' }), 30, NOW)).toBe('notice_due')
    expect(changeState(change({ effective_from: '2027-01-05', notice_sent_at: '2026-12-06T00:00:00Z' }), 30, NOW)).toBe('noticed')
    expect(changeState(change({ applied_at: '2027-07-01T00:00:00Z' }), 30, NOW)).toBe('applied')
    expect(changeState(change({ cancelled_at: '2026-12-07T00:00:00Z', notice_sent_at: '2026-12-06T00:00:00Z' }), 30, NOW)).toBe('cancelled')
    expect(bps(750)).toBe('7.5 %')
    expect(changeLine(change({}))).toBe('VAT 15 % → 10 %')
  })
})

describe('AI-assistant applications (P2q)', () => {
  it('blocked first, then by how many workspaces use them; entries without an id dropped', () => {
    const rows = oauthClients({
      clients: [
        { client_id: 'a', client_name: 'A', active_grants: 1, redirect_uris: ['https://a.example/cb'] },
        { client_id: 'b', client_name: 'B', active_grants: 5, redirect_uris: 'nope' },
        { client_id: 'c', client_name: 'C', blocked_at: '2026-12-01T00:00:00Z' },
        { client_name: 'no id' },
      ],
    })
    expect(rows.map((r) => r.client_id)).toEqual(['c', 'b', 'a'])
    expect(rows[0]).toMatchObject({ active_grants: 0, redirect_uris: [] })
    expect(oauthClients(null)).toEqual([])
  })

  it('shows where an application sends people back by host, never the full address', () => {
    expect(redirectHosts(['https://claude.ai/api/mcp/auth_callback?state=s', 'http://127.0.0.1:33418/cb', 'https://claude.ai/other', 'cursor://anysphere/cb', 'not a url'])).toEqual([
      'claude.ai',
      '127.0.0.1:33418',
      'cursor://',
      'invalid address',
    ])
  })
})
