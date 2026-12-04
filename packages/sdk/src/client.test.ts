import { describe, expect, it, vi } from 'vitest'
import { buildQuery, createClient, newIdempotencyKey } from './client'
import { describeError, ProblemError } from './problem'
import { identity } from './modules/identity'
import { ops } from './modules/ops'

type Call = { url: string; init: RequestInit }

function mockFetch(...responses: (Response | Error | ((call: Call) => Response | Promise<Response>))[]) {
  const calls: Call[] = []
  const fn = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
    const call = { url: String(url), init: init ?? {} }
    calls.push(call)
    const next = responses.length > 1 ? responses.shift()! : responses[0]!
    if (next instanceof Error) throw next
    return typeof next === 'function' ? next(call) : next.clone()
  })
  return { fetch: fn as unknown as typeof fetch, calls }
}

const json = (body: unknown, status = 200, type = 'application/json') =>
  new Response(JSON.stringify(body), { status, headers: { 'content-type': type } })
const headers = (c: Call) => c.init.headers as Record<string, string>

describe('createClient', () => {
  it('sends JSON with bearer token and parses JSON responses', async () => {
    const m = mockFetch(json({ ok: true }))
    const c = createClient({ baseUrl: 'https://api.test/', getToken: () => 'tok', fetch: m.fetch })
    await expect(c.post('/v1/sales/orders', { total_minor: 125000n, note: 'x' })).resolves.toEqual({ ok: true })
    const [call] = m.calls
    expect(call!.url).toBe('https://api.test/v1/sales/orders')
    expect(call!.init.method).toBe('POST')
    expect(headers(call!).Authorization).toBe('Bearer tok')
    expect(headers(call!)['Content-Type']).toBe('application/json')
    expect(call!.init.body).toBe('{"total_minor":"125000","note":"x"}')
    expect(headers(call!)['Idempotency-Key']).toBeUndefined()
  })

  it('encodes queries, skipping null/undefined and repeating arrays', () => {
    expect(buildQuery({ limit: 50, cursor: undefined, q: null, status: ['a', 'b'], live: true })).toBe('?limit=50&status=a&status=b&live=true')
    expect(buildQuery({})).toBe('')
  })

  it('returns undefined for 204', async () => {
    const m = mockFetch(new Response(null, { status: 204 }))
    const c = createClient({ fetch: m.fetch })
    await expect(c.delete('/v1/identity/api-keys/1')).resolves.toBeUndefined()
  })

  it('turns RFC 9457 problems into ProblemError with field errors', async () => {
    const problem = {
      type: 'urn:owletly:problem:validation_failed',
      title: 'Bad Request',
      status: 400,
      detail: 'validation failed',
      code: 'validation_failed',
      errors: [
        { field: 'phone', code: 'invalid_phone', message: 'not a BD mobile number' },
        { field: 'phone', code: 'required', message: 'second message ignored' },
      ],
      retry_after: 3,
    }
    const c = createClient({ fetch: mockFetch(json(problem, 400, 'application/problem+json')).fetch })
    const err = await c.post('/v1/crm/contacts', {}).catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ProblemError)
    const p = err as ProblemError
    expect(p.status).toBe(400)
    expect(p.code).toBe('validation_failed')
    expect(p.is('validation_failed')).toBe(true)
    expect(p.message).toBe('validation failed')
    expect(p.fieldErrors()).toEqual({ phone: 'not a BD mobile number' })
    expect(p.problem.retry_after).toBe(3)
    expect(describeError(p)).toBe('validation failed — phone: not a BD mobile number')
  })

  it('synthesises a problem for non-JSON errors', async () => {
    const c = createClient({ fetch: mockFetch(new Response('upstream exploded', { status: 500, statusText: 'Internal Server Error' })).fetch })
    const err = (await c.get('/v1/books/accounts').catch((e: unknown) => e)) as ProblemError
    expect(err.code).toBe('http_500')
    expect(err.title).toBe('Internal Server Error')
    expect(err.detail).toBe('upstream exploded')
  })

  it('calls onUnauthorized on 401 for authenticated calls only', async () => {
    const onUnauthorized = vi.fn()
    const unauthorized = json({ title: 'Unauthorized', status: 401, code: 'unauthorized' }, 401)
    const c = createClient({ fetch: mockFetch(unauthorized).fetch, getToken: () => 'expired', onUnauthorized })
    await expect(c.get('/v1/identity/me')).rejects.toBeInstanceOf(ProblemError)
    expect(onUnauthorized).toHaveBeenCalledTimes(1)
    // bad credentials at login must not bounce the app to login again
    await expect(identity.login(c, { email: 'a@b.co', password: 'nope' })).rejects.toMatchObject({ status: 401 })
    expect(onUnauthorized).toHaveBeenCalledTimes(1)
  })

  it('login is public: no Authorization header, public path', async () => {
    const m = mockFetch(json({ access_token: 't', token_type: 'Bearer' }))
    const c = createClient({ fetch: m.fetch, getToken: () => 'old' })
    const res = await identity.login(c, { email: 'owner@dhakathreads.test', password: 'owletly-dev-password' })
    expect(m.calls[0]!.url).toBe('/public/v1/identity/auth/login')
    expect(headers(m.calls[0]!).Authorization).toBeUndefined()
    // the server answers access_token; the SDK keeps the deprecated `token` alias for older callers
    expect(res.access_token).toBe('t')
    expect(res.token).toBe('t')
  })

  it('identity session routes match owletly-core (auth/signup, auth/switch-tenant, auth/logout)', async () => {
    const m = mockFetch(json({ access_token: 'a' }), json({ access_token: 'b' }), new Response(null, { status: 204 }))
    const c = createClient({ fetch: m.fetch, getToken: () => 'jwt' })
    await identity.signup(c, { tenant_name: 'Shop', slug: 'shop', email: 'a@b.co', password: 'password123', name: 'A' })
    const sw = await identity.switchTenant(c, '0190-tenant')
    await identity.logout(c)
    expect(m.calls.map((x) => x.url)).toEqual([
      '/public/v1/identity/auth/signup',
      '/v1/identity/auth/switch-tenant',
      '/v1/identity/auth/logout',
    ])
    expect(JSON.parse(String(m.calls[1]!.init?.body))).toEqual({ tenant_id: '0190-tenant' })
    expect(sw.token).toBe('b')
  })

  it('adds Idempotency-Key when asked (or for every POST with autoIdempotency) and keeps it across retries', async () => {
    const m = mockFetch(new TypeError('Failed to fetch'), json({ id: '1' }, 201))
    const c = createClient({ fetch: m.fetch })
    await c.post('/v1/sales/orders', { a: 1 }, { idempotencyKey: true })
    expect(m.calls).toHaveLength(2)
    const k1 = headers(m.calls[0]!)['Idempotency-Key']
    expect(k1).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/)
    expect(headers(m.calls[1]!)['Idempotency-Key']).toBe(k1)

    const m2 = mockFetch(json({}))
    const auto = createClient({ fetch: m2.fetch, autoIdempotency: true })
    await auto.post('/v1/x', {})
    await auto.post('/v1/x', {}, { idempotencyKey: 'my-key' })
    expect(headers(m2.calls[0]!)['Idempotency-Key']).toBeTruthy()
    expect(headers(m2.calls[1]!)['Idempotency-Key']).toBe('my-key')
  })

  it('never retries a POST without an idempotency key', async () => {
    const m = mockFetch(new TypeError('Failed to fetch'), json({}))
    const c = createClient({ fetch: m.fetch })
    const err = (await c.post('/v1/x', {}).catch((e: unknown) => e)) as ProblemError
    expect(m.calls).toHaveLength(1)
    expect(err.isNetwork).toBe(true)
    expect(err.code).toBe('network_error')
    // The SDK also serves the shopper pages (D-587): a network error never names the vendor, old or new.
    expect(err.problem.type).toBe('urn:owletly:problem:network_error')
    expect(err.problem.detail).not.toMatch(/owletly/i)
  })

  it('retries GET on 502/504 but not on other errors', async () => {
    const m = mockFetch(json({ title: 'Bad Gateway' }, 502), json({ data: [] }))
    const c = createClient({ fetch: m.fetch })
    await expect(c.get('/v1/x')).resolves.toEqual({ data: [] })
    expect(m.calls).toHaveLength(2)

    const m2 = mockFetch(json({ title: 'Service Unavailable', code: 'module_killed', status: 503 }, 503))
    const c2 = createClient({ fetch: m2.fetch })
    await expect(c2.get('/v1/shield/x')).rejects.toMatchObject({ code: 'module_killed' })
    expect(m2.calls).toHaveLength(1)
  })

  it('times out with a timeout problem', async () => {
    const hang = (call: Call) =>
      new Promise<Response>((_, reject) => call.init.signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError'))))
    const c = createClient({ fetch: mockFetch(hang).fetch, timeoutMs: 20, retries: 0 })
    await expect(c.get('/v1/slow')).rejects.toMatchObject({ code: 'timeout', status: 0 })
  })

  it('reports caller aborts as aborted', async () => {
    const ctl = new AbortController()
    const hang = (call: Call) =>
      new Promise<Response>((_, reject) => call.init.signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError'))))
    const c = createClient({ fetch: mockFetch(hang).fetch })
    const p = c.get('/v1/slow', { signal: ctl.signal })
    ctl.abort()
    await expect(p).rejects.toMatchObject({ code: 'aborted' })
  })

  it('paginates lazily through next_cursor and stops on repeats', async () => {
    const m = mockFetch((call) => {
      const cursor = new URL(call.url, 'http://x').searchParams.get('cursor')
      if (!cursor) return json({ data: [1, 2], next_cursor: 'c2' })
      if (cursor === 'c2') return json({ data: [3], next_cursor: 'c3' })
      return json({ data: [4], next_cursor: 'c3' }) // buggy server repeats a cursor
    })
    const c = createClient({ fetch: m.fetch })
    const out: number[] = []
    for await (const n of c.paginate<number>('/v1/things', { limit: 2 })) out.push(n)
    expect(out).toEqual([1, 2, 3, 4])
    expect(m.calls.map((x) => x.url)).toEqual(['/v1/things?limit=2', '/v1/things?limit=2&cursor=c2', '/v1/things?limit=2&cursor=c3'])

    const first: number[] = []
    for await (const n of c.paginate<number>('/v1/things')) {
      first.push(n)
      if (first.length === 1) break
    }
    expect(first).toEqual([1])
  })

  it('page() normalises missing fields', async () => {
    const c = createClient({ fetch: mockFetch(json({ data: [{ id: 'a' }] })).fetch })
    await expect(c.page('/v1/x')).resolves.toEqual({ data: [{ id: 'a' }], next_cursor: null })
  })

  it('ops helpers build the documented paths', async () => {
    const m = mockFetch(json({}))
    const c = createClient({ fetch: m.fetch })
    await ops.putSettings(c, 'shield', { values: { block_above: 80 }, tenant_id: 't1' })
    await ops.runAction(c, 'books', 'rebuild/balances', { input: { year: 2026 }, confirm: true })
    await ops.getKbDoc(c, 'adr/0001 record.md')
    expect(m.calls.map((x) => `${x.init.method} ${x.url}`)).toEqual([
      'PUT /ops/v1/modules/shield/settings?tenant_id=t1',
      'POST /ops/v1/modules/books/actions/rebuild%2Fbalances',
      'GET /ops/v1/kb/adr/0001%20record.md',
    ])
    expect(JSON.parse(String(m.calls[1]!.init.body))).toEqual({ input: { year: 2026 }, confirm: true })
    expect(headers(m.calls[1]!)['Idempotency-Key']).toBeTruthy()
  })
})

describe('newIdempotencyKey', () => {
  it('is a unique v4 UUID', () => {
    const a = newIdempotencyKey()
    expect(a).not.toBe(newIdempotencyKey())
    expect(a).toMatch(/^[0-9a-f-]{36}$/)
  })
})
