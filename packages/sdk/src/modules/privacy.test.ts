import { describe, expect, it, vi } from 'vitest'
import { createClient } from '../client'
import { closureCancellable, closureTokenFromSearch, exportDownloadable, privacy, privacyKeys } from './privacy'
import type { WorkspaceExport } from './privacy'

type Call = { url: string; init: RequestInit }

function mockFetch(response: (call: Call) => Response) {
  const calls: Call[] = []
  const fn = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
    const call = { url: String(url), init: init ?? {} }
    calls.push(call)
    return response(call)
  })
  return { fetch: fn as unknown as typeof fetch, calls }
}

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'content-type': status >= 400 ? 'application/problem+json' : 'application/json' } })
const headers = (c: Call) => c.init.headers as Record<string, string>

describe('privacy owner API', () => {
  it('builds the owner paths and bodies', async () => {
    const m = mockFetch(() => json({ export: null, closure: null, kept: [] }))
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'owner-jwt', fetch: m.fetch })
    await privacy.get(c)
    await privacy.requestExport(c)
    await privacy.requestClosure(c, { reason: 'closing the shop' })
    await privacy.requestClosure(c)
    await privacy.cancelClosure(c)
    const [get, exp, close, closeEmpty, cancel] = m.calls
    expect(get!.url).toBe('https://api.test/v1/identity/privacy')
    expect(exp!.url).toBe('https://api.test/v1/identity/privacy/exports')
    expect(exp!.init.method).toBe('POST')
    expect(close!.url).toBe('https://api.test/v1/identity/privacy/closure')
    expect(JSON.parse(String(close!.init.body))).toEqual({ reason: 'closing the shop' })
    expect(JSON.parse(String(closeEmpty!.init.body))).toEqual({})
    expect(cancel!.init.method).toBe('DELETE')
    for (const call of m.calls) expect(headers(call).Authorization).toBe('Bearer owner-jwt')
  })

  it('confirms a closure from the emailed link without a session', async () => {
    const m = mockFetch(() => json({ status: 'scheduled' }))
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'owner-jwt', fetch: m.fetch })
    await privacy.confirmClosure(c, 'tok-abc')
    const [call] = m.calls
    expect(call!.url).toBe('https://api.test/public/v1/identity/privacy/closure/confirm')
    expect(JSON.parse(String(call!.init.body))).toEqual({ token: 'tok-abc' })
    expect(headers(call!).Authorization).toBeUndefined()
  })

  it('surfaces the problem codes the console shows', async () => {
    const m = mockFetch(() =>
      json({ type: 'urn:owletly:problem:export_too_soon', title: 'Conflict', status: 409, code: 'export_too_soon', next_allowed_at: '2026-12-24T09:00:00Z' }, 409),
    )
    const c = createClient({ baseUrl: '', getToken: () => 'tok', fetch: m.fetch, retries: 0 })
    await expect(privacy.requestExport(c)).rejects.toMatchObject({ status: 409, code: 'export_too_soon' })
  })
})

describe('privacy ops API', () => {
  it('passes filters as query strings and names the workspace in the cancel path', async () => {
    const m = mockFetch(() => json({ data: [] }))
    const c = createClient({ baseUrl: '', getToken: () => 'ops', fetch: m.fetch })
    await privacy.listClosures(c, { status: ['scheduled', 'purging'], limit: 20 })
    await privacy.listClosures(c)
    await privacy.listExports(c, { limit: 5 })
    await privacy.opsCancelClosure(c, 'w/1', 'PRIV-9')
    const [a, b, e, cancel] = m.calls
    expect(a!.url).toBe('/ops/v1/privacy/closures?status=scheduled%2Cpurging&limit=20')
    expect(b!.url).toBe('/ops/v1/privacy/closures')
    expect(e!.url).toBe('/ops/v1/privacy/exports?limit=5')
    expect(cancel!.url).toBe('/ops/v1/privacy/closures/w%2F1/cancel')
    expect(JSON.parse(String(cancel!.init.body))).toEqual({ reason: 'PRIV-9' })
  })
})

describe('privacy helpers', () => {
  it('reads the confirmation token and judges exports and closures', () => {
    const tok = 'a'.repeat(43)
    expect(closureTokenFromSearch(`?closure=${tok}`)).toBe(tok)
    expect(closureTokenFromSearch('?closure=short')).toBeNull()
    expect(closureTokenFromSearch('')).toBeNull()
    const ready: WorkspaceExport = { id: 'x', status: 'ready', requested_at: '', size_bytes: 1, row_count: 1, modules: [], download_url: 'https://api/x', expires_at: '2026-12-24T10:00:00Z' }
    expect(exportDownloadable(ready, new Date('2026-12-24T09:00:00Z'))).toBe(true)
    expect(exportDownloadable(ready, new Date('2026-12-24T11:00:00Z'))).toBe(false)
    expect(exportDownloadable({ ...ready, status: 'pending', download_url: undefined })).toBe(false)
    expect(exportDownloadable(null)).toBe(false)
    expect(closureCancellable({ status: 'scheduled', requested_at: '' })).toBe(true)
    expect(closureCancellable({ status: 'purging', requested_at: '' })).toBe(false)
    expect(closureCancellable(null)).toBe(false)
    expect(privacyKeys.opsClosures({ status: ['done'] })).toEqual(['privacy', 'ops', 'closures', { status: ['done'] }])
  })
})
