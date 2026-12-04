import { describe, expect, it, vi } from 'vitest'
import { createClient } from '../client'
import { ProblemError } from '../problem'
import { ANCHORS, arAssetFor, arPlatform, bpToPercent, canOrder, createVisitTracker, discountPercent, tokenFromUrl, tryOn, tryKeys } from './try'
import type { Experience, PublicAsset, PublicPrice } from './try'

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
const asset = (kind: PublicAsset['kind']): PublicAsset => ({ id: kind, kind, name: kind, url: `https://cdn.test/${kind}`, poster_url: null, size_bytes: 1, content_type: '', metadata: {} })

describe('try public API', () => {
  it('reads the page with the token as the only credential', async () => {
    const m = mockFetch(() => json({ state: 'ready' }))
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'merchant-jwt', fetch: m.fetch })
    await tryOn.experience(c, 'tok/en+1')
    await tryOn.visit(c, 'tok/en+1', { type: 'view' })
    await tryOn.checkout(c, 'tok/en+1', 's-1')
    await tryOn.checkout(c, 'tok/en+1')
    const [get, ev, co, co2] = m.calls
    expect(get!.url).toBe('https://api.test/public/v1/try/experiences/tok%2Fen%2B1')
    expect(ev!.url).toBe('https://api.test/public/v1/try/experiences/tok%2Fen%2B1/events')
    expect(co!.url).toBe('https://api.test/public/v1/try/experiences/tok%2Fen%2B1/checkout')
    for (const call of m.calls) expect(headers(call).Authorization).toBeUndefined() // never send the merchant's bearer to a customer page
    expect(JSON.parse(String(ev!.init.body))).toEqual({ type: 'view' })
    expect(JSON.parse(String(co!.init.body))).toEqual({ session_id: 's-1' })
    expect(co2!.init.body).toBeUndefined()
  })

  it('does not sign the merchant out on a dead link', async () => {
    const onUnauthorized = vi.fn()
    const m = mockFetch(() => json({ type: 'urn:owletly:problem:link_revoked', title: 'Not Found', status: 404, code: 'link_revoked' }, 404))
    const c = createClient({ baseUrl: '', onUnauthorized, fetch: m.fetch })
    await expect(tryOn.experience(c, 'x')).rejects.toMatchObject({ status: 404, code: 'link_revoked' })
    await expect(tryOn.experience(c, 'x')).rejects.toBeInstanceOf(ProblemError)
    expect(onUnauthorized).not.toHaveBeenCalled()
  })
})

describe('try tenant API', () => {
  it('builds paths, queries and bodies', async () => {
    const m = mockFetch(() => json({ data: [], next_cursor: null }))
    const c = createClient({ baseUrl: '', getToken: () => 'tok', fetch: m.fetch })
    await tryOn.listAssets(c, { product_id: 'p1', kind: 'glb', status: 'ready', limit: 20 })
    await tryOn.createAsset(c, { product_id: 'p1', kind: 'usdz', url: 'https://cdn.test/a.usdz' })
    await tryOn.updateAsset(c, 'a 1', { poster_url: null, version: 3 })
    await tryOn.deleteAsset(c, 'a1')
    await tryOn.validateAsset(c, 'a1')
    await tryOn.listShareLinks(c, { state: 'active', contact_id: 'c1' })
    await tryOn.createShareLink(c, { product_id: 'p1', contact_id: 'c1', ttl_hours: 24 })
    await tryOn.revokeShareLink(c, 'l1', 'posted publicly')
    await tryOn.revokeShareLink(c, 'l2')
    await tryOn.listVisits(c, { device: 'mobile', converted: true })
    await tryOn.analytics(c, { from: '2026-11-01', to: '2026-11-18', product_id: 'p1' })
    await tryOn.meta(c)
    const u = m.calls.map((x) => `${x.init.method} ${x.url}`)
    expect(u).toEqual([
      'GET /v1/try/assets?product_id=p1&kind=glb&status=ready&limit=20',
      'POST /v1/try/assets',
      'PATCH /v1/try/assets/a%201',
      'DELETE /v1/try/assets/a1',
      'POST /v1/try/assets/a1/validate',
      'GET /v1/try/share-links?state=active&contact_id=c1',
      'POST /v1/try/share-links',
      'POST /v1/try/share-links/l1/revoke',
      'POST /v1/try/share-links/l2/revoke',
      'GET /v1/try/sessions?device=mobile&converted=true',
      'GET /v1/try/analytics?from=2026-11-01&to=2026-11-18&product_id=p1',
      'GET /v1/try/meta',
    ])
    expect(headers(m.calls[0]!).Authorization).toBe('Bearer tok')
    expect(headers(m.calls[1]!)['Idempotency-Key']).toBeTruthy() // creating POSTs are safe to retry
    expect(headers(m.calls[6]!)['Idempotency-Key']).toBeTruthy()
    expect(JSON.parse(String(m.calls[2]!.init.body))).toEqual({ poster_url: null, version: 3 }) // an explicit null clears the poster
    expect(JSON.parse(String(m.calls[7]!.init.body))).toEqual({ reason: 'posted publicly' })
    expect(m.calls[8]!.init.body).toBeUndefined()
  })
})

describe('try helpers', () => {
  it('extracts tokens from URLs', () => {
    expect(tokenFromUrl('https://shop.test/try/AbC_-123?x=1#top')).toBe('AbC_-123')
    expect(tokenFromUrl('  /try/AbC/  ')).toBe('AbC')
    expect(tokenFromUrl('AbC')).toBe('AbC')
    expect(tokenFromUrl('')).toBe('')
  })

  it('formats rates and discounts', () => {
    expect(bpToPercent(2742)).toBe(27.4)
    expect(bpToPercent(0)).toBe(0)
    expect(bpToPercent(10000)).toBe(100)
    const p = (amount: number, list: number, on = amount < list): PublicPrice => ({ amount_minor: amount, list_minor: list, currency: 'BDT', display: '', on_sale: on, rule: 'base', pre_order: false })
    expect(discountPercent(p(160000, 200000))).toBe(20)
    expect(discountPercent(p(200000, 200000))).toBe(0)
    expect(discountPercent(p(1, 0, true))).toBe(0)
    expect(discountPercent(null)).toBe(0)
  })

  it('picks the AR asset the platform can launch', () => {
    const assets = [asset('glb'), asset('usdz'), asset('image360')]
    expect(arAssetFor(assets, 'ios')?.kind).toBe('usdz')
    expect(arAssetFor(assets, 'android')?.kind).toBe('glb')
    expect(arAssetFor(assets, 'other')).toBeNull()
    expect(arAssetFor([asset('glb')], 'ios')).toBeNull() // no usdz: Quick Look cannot open a glb
    expect(arPlatform('Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X)')).toBe('ios')
    expect(arPlatform('Mozilla/5.0 (Linux; Android 14; SM-A546E)')).toBe('android')
    expect(arPlatform('Mozilla/5.0 (Windows NT 10.0)')).toBe('other')
  })

  it('knows when the order button shows', () => {
    const base = { state: 'ready', checkout: { available: true, url: null } } as unknown as Experience
    expect(canOrder(base)).toBe(true)
    expect(canOrder({ ...base, checkout: { available: false, url: null, reason: 'disabled' } } as Experience)).toBe(false)
    expect(canOrder({ ...base, state: 'unavailable' } as Experience)).toBe(false)
  })

  it('lists anchors per kind like the server', () => {
    expect(ANCHORS.glb[0]).toBe('floor')
    expect(ANCHORS.image360).toEqual([])
    expect(ANCHORS.face_overlay).toContain('eyes')
  })

  it('has stable query keys', () => {
    expect(tryKeys.experience('t')).toEqual(['try', 'public', 'experience', 't'])
    expect(tryKeys.assets({ kind: 'glb' })).toEqual(['try', 'assets', { kind: 'glb' }])
  })
})

describe('createVisitTracker', () => {
  it('keeps the session id and the elapsed time', async () => {
    let t = 1_000
    let n = 0
    const m = mockFetch(() => json({ session_id: 'sess-1', recorded: true, started: n++ === 0 }))
    const c = createClient({ baseUrl: '', fetch: m.fetch })
    const tr = createVisitTracker(c, 'tok', () => t)
    expect(tr.sessionId).toBeNull()
    await tr.track('view')
    t += 4_200
    await tr.track('rotate')
    const bodies = m.calls.map((x) => JSON.parse(String(x.init.body)))
    expect(bodies[0]).toEqual({ type: 'view', duration_ms: 0 })
    expect(bodies[1]).toEqual({ type: 'rotate', duration_ms: 4200, session_id: 'sess-1' })
    expect(tr.sessionId).toBe('sess-1')
  })

  it('never throws, and ignores bots', async () => {
    const down = mockFetch(() => json({ title: 'x', status: 500, code: 'internal' }, 500))
    const c = createClient({ baseUrl: '', fetch: down.fetch, retries: 0 })
    await expect(createVisitTracker(c, 'tok').track('view')).resolves.toBeNull()
    const bot = mockFetch(() => json({ session_id: null, recorded: false, started: false, reason: 'bot' }))
    const c2 = createClient({ baseUrl: '', fetch: bot.fetch })
    const tr = createVisitTracker(c2, 'tok')
    await expect(tr.track('view')).resolves.toBeNull()
    expect(tr.sessionId).toBeNull()
  })

  it('creates the cart link for the visit', async () => {
    const m = mockFetch((call) =>
      call.url.endsWith('/events') ? json({ session_id: 's9', recorded: true, started: true }) : json({ url: 'https://shop.test/o/abc', session_id: 's9' }),
    )
    const c = createClient({ baseUrl: '', fetch: m.fetch })
    const tr = createVisitTracker(c, 'tok')
    await tr.track('view')
    expect(await tr.checkout()).toBe('https://shop.test/o/abc')
    expect(JSON.parse(String(m.calls[1]!.init.body))).toEqual({ session_id: 's9' })
  })
})
