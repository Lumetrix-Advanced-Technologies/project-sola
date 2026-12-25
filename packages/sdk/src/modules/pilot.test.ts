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
    expect(Object.keys(pilot).sort()).toEqual(['getAgent', 'listActions'])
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
