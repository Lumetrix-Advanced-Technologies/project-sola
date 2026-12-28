import { describe, expect, it, vi } from 'vitest'
import { API_UNREACHABLE_CROSS_ORIGIN, bindingCredentials, buildQuery, checkApiReachable, createClient, isCrossOrigin, newIdempotencyKey } from './client'
import { describeError, ProblemError } from './problem'
import { identity } from './modules/identity'
import { ops } from './modules/ops'
import { shield } from './modules/shield'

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
    await expect(identity.login(c, { email: 'a@b.example', password: 'nope' })).rejects.toMatchObject({ status: 401 })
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
    // BUG-0436: the workspace's country (ISO 3166-1 alpha-2, picks the country pack) is part of the typed input
    await identity.signup(c, { tenant_name: 'Shop', slug: 'shop', email: 'a@b.example', password: 'password123', name: 'A', country: 'AU' })
    const sw = await identity.switchTenant(c, '0190-tenant')
    await identity.logout(c)
    expect(m.calls.map((x) => x.url)).toEqual([
      '/public/v1/identity/auth/signup',
      '/v1/identity/auth/switch-tenant',
      '/v1/identity/auth/logout',
    ])
    expect(JSON.parse(String(m.calls[0]!.init?.body))).toMatchObject({ slug: 'shop', country: 'AU' })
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

  it("page() keeps the envelope's other fields, such as shield's verification total", async () => {
    const c = createClient({ fetch: mockFetch(json({ data: [{ id: 'v1' }], next_cursor: 'n2', total: 37 })).fetch })
    const page = await shield.listVerifications(c, { state: 'manual_review', limit: 1 })
    expect(page).toEqual({ data: [{ id: 'v1' }], next_cursor: 'n2', total: 37 })
    expect(page.total).toBe(37)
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

describe('credentials and origins (2026-12-05)', () => {
  it('tells a cross-origin API apart', () => {
    expect(isCrossOrigin('', 'https://app.owletly.example')).toBe(false)
    expect(isCrossOrigin('/api', 'https://app.owletly.example')).toBe(false)
    expect(isCrossOrigin('https://app.owletly.example', 'https://app.owletly.example')).toBe(false)
    expect(isCrossOrigin('https://app.owletly.example/', 'https://app.owletly.example')).toBe(false)
    expect(isCrossOrigin('https://api.owletly.example', 'https://app.owletly.example')).toBe(true)
    expect(isCrossOrigin('http://localhost:8080', 'http://localhost:5173')).toBe(true)
    expect(isCrossOrigin('https://api.owletly.example', '')).toBe(false)
    expect(isCrossOrigin('https://api.owletly.example', 'null')).toBe(false)
    expect(bindingCredentials({ baseUrl: 'https://api.owletly.example' }, 'https://app.owletly.example')).toBe('include')
    expect(bindingCredentials({ baseUrl: '' }, 'https://app.owletly.example')).toBe('same-origin')
  })

  it('sends same-origin by default and the per-call credentials when given', async () => {
    const seen: (RequestCredentials | undefined)[] = []
    const fetchFn = async (_u: RequestInfo | URL, init?: RequestInit) => {
      seen.push(init?.credentials)
      return new Response('{}', { status: 200, headers: { 'content-type': 'application/json' } })
    }
    const c = createClient({ baseUrl: 'https://api.owletly.example', fetch: fetchFn as typeof fetch })
    await c.get('/v1/x')
    await c.post('/v1/y', {}, { credentials: 'include' })
    expect(seen).toEqual(['same-origin', 'include'])
  })

  it('repeats a credentialed call once without cookies when the API refuses credentialed CORS (review 2026-12-05)', async () => {
    // a console origin missing from OWLETLY_CORS_CREDENTIAL_ORIGINS: the browser refuses the preflight, fetch throws
    const m = mockFetch(new TypeError('Failed to fetch'), json({ id: 'st_1', authorize_url: 'https://x' }, 201))
    const c = createClient({ baseUrl: 'https://api.owletly.example', fetch: m.fetch, retries: 0 })
    await expect(c.post('/v1/connect/connections', { platform: 'shopify' }, { credentials: 'include' })).resolves.toEqual({
      id: 'st_1',
      authorize_url: 'https://x',
    })
    expect(m.calls.map((x) => x.init.credentials)).toEqual(['include', 'same-origin'])
    // a real outage still fails after the uncredentialed attempt (no loop), and same-origin calls are not repeated
    const down = mockFetch(new TypeError('Failed to fetch'))
    const d = createClient({ baseUrl: 'https://api.owletly.example', fetch: down.fetch, retries: 0 })
    // (cross-origin and online: reported as the deployment's problem, hosting-topology.md WEB-10)
    await expect(d.post('/v1/connect/connections', {}, { credentials: 'include' })).rejects.toMatchObject({ problem: { code: API_UNREACHABLE_CROSS_ORIGIN, status: 0 } })
    expect(down.calls.map((x) => x.init.credentials)).toEqual(['include', 'same-origin'])
    const plain = mockFetch(new TypeError('Failed to fetch'))
    const p = createClient({ baseUrl: 'https://api.owletly.example', fetch: plain.fetch, retries: 0 })
    await expect(p.post('/v1/y', {})).rejects.toBeInstanceOf(ProblemError)
    expect(plain.calls).toHaveLength(1)
  })
})

describe('typed ops action results (2026-12-05)', () => {
  it('reads a connect action result without casts', async () => {
    const { actionResultOf } = await import('./modules/ops')
    const res = { result: { queued: ['orders', 'inventory'] } }
    expect(actionResultOf('connect.resync_connection', res)?.queued).toEqual(['orders', 'inventory'])
    expect(actionResultOf('closer.meta_resubscribe', { result: { warnings: ['page 1 failed'] } })?.warnings).toEqual(['page 1 failed'])
    expect(actionResultOf('connect.kill_connection', { result: null })).toBeUndefined()
  })
})

/** navigator.onLine for the duration of one test. */
function setOnline(v: boolean) {
  const spy = vi.spyOn(globalThis.navigator, 'onLine', 'get').mockReturnValue(v)
  return () => spy.mockRestore()
}

describe('a cross-origin API that does not answer (hosting-topology.md WEB-10)', () => {
  it('online: api_unreachable_cross_origin with the API origin and a CORS / CSP hint, still a network problem', async () => {
    expect(isCrossOrigin('https://api.owletly.example')).toBe(true) // jsdom's page is http://localhost:3000
    const m = mockFetch(new TypeError('Failed to fetch'))
    const c = createClient({ baseUrl: 'https://api.owletly.example/', fetch: m.fetch, retries: 0 })
    const err = (await c.get('/v1/x').catch((e: unknown) => e)) as ProblemError
    expect(err.isNetwork).toBe(true)
    expect(err.code).toBe('api_unreachable_cross_origin')
    expect(err.problem).toMatchObject({ status: 0, type: 'urn:owletly:problem:api_unreachable_cross_origin', title: 'Server not reachable', api_origin: 'https://api.owletly.example' })
    expect(err.detail).toContain('api.owletly.example')
    // online is also a Wi-Fi without internet or an API restarting: the connection comes first, the deployment second
    expect(err.detail).toBe('Could not reach the server at api.owletly.example. Check your connection; if it works, this site may not be allowed to call that server.')
    expect(String(err.problem.hint)).toMatch(/CORS.*OWLETLY_CORS_ORIGINS.*Content-Security-Policy.*connect-src/)
    // the shopper pages use this client: the words never name the vendor (D-587); the host is the API's own
    expect(err.detail!.replace('api.owletly.example', '')).not.toMatch(/owletly/i)
    expect(describeError(err)).toBe(err.detail)
  })

  it('offline, or same-origin, it stays network_error', async () => {
    const restore = setOnline(false)
    try {
      const m = mockFetch(new TypeError('Failed to fetch'))
      const c = createClient({ baseUrl: 'https://api.owletly.example', fetch: m.fetch, retries: 0 })
      await expect(c.get('/v1/x')).rejects.toMatchObject({ problem: { code: 'network_error' } })
    } finally {
      restore()
    }
    const same = createClient({ baseUrl: '', fetch: mockFetch(new TypeError('Failed to fetch')).fetch, retries: 0 })
    await expect(same.get('/v1/x')).rejects.toMatchObject({ problem: { code: 'network_error' } })
    const sameAbsolute = createClient({ baseUrl: globalThis.location.origin, fetch: mockFetch(new TypeError('x')).fetch, retries: 0 })
    await expect(sameAbsolute.get('/v1/x')).rejects.toMatchObject({ problem: { code: 'network_error' } })
  })

  it('checkApiReachable: a plain, uncredentialed GET of /healthz on the API origin; any answer is reachable', async () => {
    const ok = mockFetch(json({ code: 'unavailable' }, 503))
    expect(await checkApiReachable('https://api.owletly.example', { fetch: ok.fetch })).toEqual({ state: 'ok' })
    expect(ok.calls[0]!.url).toBe('https://api.owletly.example/healthz')
    expect(ok.calls[0]!.init).toMatchObject({ method: 'GET', mode: 'cors', credentials: 'omit', cache: 'no-store' })
    expect(ok.calls[0]!.init.headers).toBeUndefined() // no header that would need a preflight
    const refused = mockFetch(new TypeError('Failed to fetch'))
    expect(await checkApiReachable('https://api.owletly.example', { fetch: refused.fetch })).toEqual({ state: 'unreachable', origin: 'https://api.owletly.example' })
    const never = mockFetch(json({}))
    expect(await checkApiReachable('', { fetch: never.fetch })).toEqual({ state: 'skipped', reason: 'same-origin' })
    const restore = setOnline(false)
    try {
      expect(await checkApiReachable('https://api.owletly.example', { fetch: never.fetch })).toEqual({ state: 'skipped', reason: 'offline' })
    } finally {
      restore()
    }
    expect(never.calls).toHaveLength(0)
  })
})
