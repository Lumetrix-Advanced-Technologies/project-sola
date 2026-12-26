import { describe, expect, it, vi } from 'vitest'
import { createClient } from '../client'
import { pilot, pilotKeys } from './pilot'

function mockFetch(body: unknown) {
  const calls: { url: string; init: RequestInit }[] = []
  const fn = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(url), init: init ?? {} })
    return new Response(JSON.stringify(body), { status: 200, headers: { 'content-type': 'application/json' } })
  })
  return { fetch: fn as unknown as typeof fetch, calls }
}

describe('pilot client (owlKEEPER autopilot, C1/C2)', () => {
  it('reads the catalogue and the agent principal, and has no call that runs an action', async () => {
    const m = mockFetch({ data: [], agent: { principal: null, active: false, actions: [], enabled: false } })
    const c = createClient({ baseUrl: 'https://api.test', fetch: m.fetch })
    const list = await pilot.listActions(c)
    await pilot.getAgent(c)
    expect(m.calls.map((x) => x.url)).toEqual(['https://api.test/v1/pilot/actions', 'https://api.test/v1/pilot/agent'])
    expect(m.calls.every((x) => (x.init.method ?? 'GET') === 'GET')).toBe(true)
    expect(list.agent.principal).toBeNull()
    expect(Object.keys(pilot).sort()).toEqual(['approve', 'getAgent', 'getApproval', 'getProposal', 'listActions', 'listApprovals', 'listPolicies',
      'listProposals', 'reject', 'release', 'removeBranchPolicy', 'resumePolicy', 'setPolicy', 'shadow', 'stop'])
    expect(pilotKeys.actions()).toEqual(['pilot', 'actions'])
  })

  it('carries the branches the principal reaches (its giver\'s)', async () => {
    const principal = { id: 'a1', tenant_id: 't1', agent: 'pilot', name: 'pilot@shop', permissions: ['sales.order.manage'],
      branch_ids: ['b1'], created_by: 'u1', created_at: '2026-12-25T00:00:00Z' }
    const m = mockFetch({ principal, active: true, actions: ['sales.order.confirm'], enabled: true })
    const c = createClient({ baseUrl: 'https://api.test', fetch: m.fetch })
    const got = await pilot.getAgent(c)
    expect(got.principal?.branch_ids).toEqual(['b1'])
    expect(got.actions).toEqual(['sales.order.confirm'])
  })
})

describe('pilot policies (C3)', () => {
  it('reads, writes the whole policy and removes a branch\'s own', async () => {
    const m = mockFetch({ data: [], currency: 'BDT', zone: 'Asia/Dhaka', two_step_threshold_minor: 500000, act_available: false,
      dry_run_days_required: 7, can_override_dry_run: true, enabled: false, branch_ids: null })
    const c = createClient({ baseUrl: 'https://api.test', fetch: m.fetch })
    const v = await pilot.listPolicies(c)
    await pilot.setPolicy(c, 'sales.order.confirm', { mode: 'dry_run', branch_id: 'b1', daily_count: 20, quiet_hours: { start: '22:00', end: '08:00' }, version: 0 })
    await pilot.removeBranchPolicy(c, 'sales.order.confirm', 'b1')
    expect(v.two_step_threshold_minor).toBe(500000)
    expect(m.calls.map((x) => [x.init.method ?? 'GET', x.url])).toEqual([
      ['GET', 'https://api.test/v1/pilot/policies'],
      ['PUT', 'https://api.test/v1/pilot/policies/sales.order.confirm'],
      ['DELETE', 'https://api.test/v1/pilot/policies/sales.order.confirm?branch_id=b1'],
    ])
    expect(JSON.parse(String(m.calls[1]!.init.body))).toEqual({ mode: 'dry_run', branch_id: 'b1', daily_count: 20,
      quiet_hours: { start: '22:00', end: '08:00' }, version: 0 })
    expect(pilotKeys.policies()).toEqual(['pilot', 'policies'])
  })
})

describe('pilot proposals (C4)', () => {
  it('lists the proposals with filters and a page cursor, and reads one; both only read', async () => {
    const m = mockFetch({ data: [], next_before: null, enabled: true, rules: [] })
    const c = createClient({ baseUrl: 'https://api.test', fetch: m.fetch })
    const v = await pilot.listProposals(c, { status: 'failed', before: '2026-12-25T10:00:00Z,p1', limit: 20 })
    await pilot.listProposals(c)
    await pilot.getProposal(c, 'p1')
    expect(v.next_before).toBeNull()
    expect(m.calls.map((x) => [x.init.method ?? 'GET', x.url])).toEqual([
      ['GET', 'https://api.test/v1/pilot/proposals?status=failed&before=2026-12-25T10%3A00%3A00Z%2Cp1&limit=20'],
      ['GET', 'https://api.test/v1/pilot/proposals'],
      ['GET', 'https://api.test/v1/pilot/proposals/p1'],
    ])
    expect(pilotKeys.proposals({ status: 'failed' })).toEqual(['pilot', 'proposals', { status: 'failed' }])
    expect(pilotKeys.proposal('p1')).toEqual(['pilot', 'proposal', 'p1'])
  })
})

describe('pilot approvals (C5)', () => {
  it('lists the inbox and approves or rejects one approval, never naming an action', async () => {
    const m = mockFetch({ data: [], pending: 0, enabled: true, ttl_hours: 24 })
    const c = createClient({ baseUrl: 'https://api.test', fetch: m.fetch })
    const v = await pilot.listApprovals(c)
    await pilot.listApprovals(c, 'all')
    await pilot.getApproval(c, 'a 1')
    await pilot.approve(c, 'a1')
    await pilot.reject(c, 'a2', 'the customer cancelled')
    expect(v.ttl_hours).toBe(24)
    expect(m.calls.map((x) => [x.init.method ?? 'GET', x.url])).toEqual([
      ['GET', 'https://api.test/v1/pilot/approvals?status=pending'],
      ['GET', 'https://api.test/v1/pilot/approvals?status=all'],
      ['GET', 'https://api.test/v1/pilot/approvals/a%201'],
      ['POST', 'https://api.test/v1/pilot/approvals/a1/approve'],
      ['POST', 'https://api.test/v1/pilot/approvals/a2/reject'],
    ])
    expect(m.calls[3]!.init.body).toBeUndefined()
    expect(JSON.parse(String(m.calls[4]!.init.body))).toEqual({ reason: 'the customer cancelled' })
    expect(pilotKeys.approvals()).toEqual(['pilot', 'approvals', 'pending'])
    expect(pilotKeys.approval('a1')).toEqual(['pilot', 'approval', 'a1'])
  })
})

describe('pilot dry run and safety (C6, C7)', () => {
  it('reads the shadow log, stops, releases and resumes a paused action', async () => {
    const m = mockFetch({ stop: null, enabled: false })
    const c = createClient({ baseUrl: 'https://api.test', fetch: m.fetch })
    await pilot.shadow(c, { days: 7, action: 'sales.order.confirm' })
    await pilot.stop(c, 'it confirmed the wrong orders')
    await pilot.stop(c)
    await pilot.release(c)
    await pilot.resumePolicy(c, 'sales.order.confirm')
    expect(m.calls.map((x) => [x.init.method ?? 'GET', x.url])).toEqual([
      ['GET', 'https://api.test/v1/pilot/shadow?days=7&action=sales.order.confirm'],
      ['POST', 'https://api.test/v1/pilot/stop'],
      ['POST', 'https://api.test/v1/pilot/stop'],
      ['POST', 'https://api.test/v1/pilot/release'],
      ['POST', 'https://api.test/v1/pilot/policies/sales.order.confirm/resume'],
    ])
    expect(JSON.parse(String(m.calls[1]!.init.body))).toEqual({ reason: 'it confirmed the wrong orders' })
    expect(m.calls[2]!.init.body).toBeUndefined()
    expect(pilotKeys.shadow({ days: 7 })).toEqual(['pilot', 'shadow', { days: 7 }])
  })
})
