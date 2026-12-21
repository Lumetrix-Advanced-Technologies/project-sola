import { createHmac } from 'node:crypto'
import { describe, expect, it, vi } from 'vitest'
import { createClient } from '../client'
import {
  developer,
  developerKeys,
  draftRoom,
  keyPolicyProblem,
  listingJobFinished,
  mcpConfig,
  PRESET_DEFAULT_ROLE,
  SCOPE_PRESETS,
  verifyWebhookSignature,
} from './developer'

function mockFetch(body: unknown = { data: [] }) {
  const calls: { url: string; init: RequestInit }[] = []
  const fn = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(url), init: init ?? {} })
    return new Response(JSON.stringify(body), { status: 200, headers: { 'content-type': 'application/json' } })
  })
  return { fetch: fn as unknown as typeof fetch, calls }
}

describe('developer API', () => {
  it('builds paths, methods and bodies', async () => {
    const m = mockFetch()
    const c = createClient({ baseUrl: '', getToken: () => 'tok', fetch: m.fetch })
    await developer.createKey(c, { name: 'zap', roles: ['owner'], scopes: SCOPE_PRESETS.zapier })
    await developer.listEventTypes(c)
    await developer.createEndpoint(c, { url: 'https://hooks.zapier.com/x', event_types: ['sales.order.created'] })
    await developer.updateEndpoint(c, 'e 1', { enabled: true })
    await developer.rotateSecret(c, 'e1')
    await developer.sendTest(c, 'e1')
    await developer.listDeliveries(c, 'e1', { status: 'failed', limit: 20 })
    await developer.replayDelivery(c, 'd1')
    await developer.deleteEndpoint(c, 'e1')
    await developer.listMcpTools(c)
    await developer.generateDrafts(c, { product_ids: ['p1'], connection_ids: ['c1'], languages: ['en', 'bn'] })
    await developer.listDrafts(c, { product_id: 'p1', status: 'approved' })
    await developer.editDraft(c, 'd1', { title: 'New' })
    await developer.approveDraft(c, 'd1')
    await developer.publishDraft(c, 'd1')
    expect(m.calls.map((x) => `${x.init.method} ${x.url}`)).toEqual([
      'POST /v1/identity/api-keys',
      'GET /v1/connect/webhook-events',
      'POST /v1/connect/webhook-endpoints',
      'PATCH /v1/connect/webhook-endpoints/e%201',
      'POST /v1/connect/webhook-endpoints/e1/rotate-secret',
      'POST /v1/connect/webhook-endpoints/e1/test',
      'GET /v1/connect/webhook-endpoints/e1/deliveries?status=failed&limit=20',
      'POST /v1/connect/webhook-deliveries/d1/replay',
      'DELETE /v1/connect/webhook-endpoints/e1',
      'GET /v1/connect/mcp/tools',
      'POST /v1/connect/listing-drafts/generate',
      'GET /v1/connect/listing-drafts?product_id=p1&status=approved',
      'PATCH /v1/connect/listing-drafts/d1',
      'POST /v1/connect/listing-drafts/d1/approve',
      'POST /v1/connect/listing-drafts/d1/publish',
    ])
    expect(JSON.parse(String(m.calls[0]!.init.body))).toEqual({ name: 'zap', roles: ['owner'], scopes: ['read', 'write', 'webhooks:manage'] })
    expect((m.calls[0]!.init.headers as Record<string, string>)['Idempotency-Key']).toBeTruthy()
  })
})

describe('verifyWebhookSignature', () => {
  const secret = 'whsec_test'
  const body = '{"id":"e1","type":"sales.order.created"}'
  const t = 1_800_000_000
  const sig = (s: string) => createHmac('sha256', s).update(`${t}.${body}`).digest('hex')

  it('accepts the current and the previous secret within the tolerance', async () => {
    const header = `t=${t},v1=${sig(secret)},v1=${sig('whsec_old')}`
    expect(await verifyWebhookSignature(secret, header, body, 300, t + 60)).toBe(true)
    expect(await verifyWebhookSignature('whsec_old', header, body, 300, t + 60)).toBe(true)
  })

  it('refuses a wrong secret, a tampered body, a stale timestamp and garbage', async () => {
    const header = `t=${t},v1=${sig(secret)}`
    expect(await verifyWebhookSignature('whsec_other', header, body, 300, t)).toBe(false)
    expect(await verifyWebhookSignature(secret, header, body + ' ', 300, t)).toBe(false)
    expect(await verifyWebhookSignature(secret, header, body, 300, t + 301)).toBe(false)
    expect(await verifyWebhookSignature(secret, 'nonsense', body, 300, t)).toBe(false)
  })
})

describe('helpers', () => {
  it('computes the room left on a channel and the MCP config', () => {
    const room = draftRoom({ title: 'সুতি পাঞ্জাবি', bullets: ['a', 'bb'], limits: { title: 150, bullets: 6, bullet: 150, description: 5000, html: false, source: '' } })
    expect(room).toEqual({ title: 150 - 13, bullets: 4, bullet: [149, 148] })
    expect(mcpConfig('https://api.owletly.com/')).toEqual({
      mcpServers: { owletly: { type: 'http', url: 'https://api.owletly.com/mcp', headers: { Authorization: 'Bearer ${OWLETLY_API_KEY}' } } },
    })
  })
})

describe('listing jobs', () => {
  it('starts a job, lists and reads jobs', async () => {
    const m = mockFetch({ data: [], job: { id: 'j1', status: 'queued', total: 2, done: 0 } })
    const c = createClient({ baseUrl: '', getToken: () => 'tok', fetch: m.fetch })
    const res = await developer.generateDrafts(c, { product_ids: ['p1', 'p2'], connection_ids: ['c1'], async: true })
    expect(res.job?.id).toBe('j1')
    expect(JSON.parse(String(m.calls[0]?.init.body))).toEqual({ product_ids: ['p1', 'p2'], connection_ids: ['c1'], async: true })
    await developer.listListingJobs(c, { status: 'running' })
    await developer.getListingJob(c, 'j 1')
    expect(m.calls.map((x) => `${x.init.method} ${x.url}`)).toEqual([
      'POST /v1/connect/listing-drafts/generate',
      'GET /v1/connect/listing-jobs?status=running',
      'GET /v1/connect/listing-jobs/j%201',
    ])
    expect(developerKeys.listingJob('j1')).toEqual(['developer', 'listing-jobs', 'j1'])
  })

  it('knows when to stop polling', () => {
    expect(listingJobFinished({ status: 'queued' })).toBe(false)
    expect(listingJobFinished({ status: 'running' })).toBe(false)
    expect(listingJobFinished({ status: 'succeeded' })).toBe(true)
    expect(listingJobFinished({ status: 'partial' })).toBe(true)
    expect(listingJobFinished({ status: 'failed' })).toBe(true)
  })
})

// NEW-18 (D-1080): Sales by default, no full-access keys; assistant orders above the amount wait for a person.
describe('developer NEW-18 key policy and confirmations', () => {
  it('starts every preset with a least-privilege role, never owner', () => {
    expect(PRESET_DEFAULT_ROLE.assistant).toBe('sales')
    expect(PRESET_DEFAULT_ROLE.assistant_read).toBe('viewer')
    for (const r of Object.values(PRESET_DEFAULT_ROLE)) expect(r).not.toBe('owner')
  })

  it('mirrors the server refusals', () => {
    expect(keyPolicyProblem(['viewer'], ['write', 'mcp:write', 'webhooks:manage'])).toBe('full_access_key_refused')
    expect(keyPolicyProblem(['owner'], SCOPE_PRESETS.assistant)).toBe('assistant_key_owner_refused')
    expect(keyPolicyProblem(['owner'], SCOPE_PRESETS.rest)).toBeNull()
    expect(keyPolicyProblem(['admin'], SCOPE_PRESETS.assistant)).toBeNull()
  })

  it('lists, approves and rejects assistant orders; reads the MCP OAuth metadata without a token', async () => {
    const m = mockFetch()
    const c = createClient({ baseUrl: '', getToken: () => 'tok', fetch: m.fetch })
    await developer.listMcpConfirmations(c)
    await developer.approveMcpConfirmation(c, 'c 1')
    await developer.rejectMcpConfirmation(c, 'c2', 'wrong address')
    await developer.mcpResourceMetadata(c)
    expect(m.calls.map((x) => `${x.init.method} ${x.url}`)).toEqual([
      'GET /v1/connect/mcp/confirmations?status=pending',
      'POST /v1/connect/mcp/confirmations/c%201/approve',
      'POST /v1/connect/mcp/confirmations/c2/reject',
      'GET /.well-known/oauth-protected-resource/mcp',
    ])
    expect(JSON.parse(String(m.calls[2]!.init.body))).toEqual({ reason: 'wrong address' })
    expect((m.calls[3]!.init.headers as Record<string, string>).Authorization).toBeUndefined()
    expect(developerKeys.confirmations()).toEqual(['developer', 'mcp-confirmations', 'pending'])
  })
})
