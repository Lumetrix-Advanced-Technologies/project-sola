import { describe, expect, it, vi } from 'vitest'
import { createClient } from '../client'
import { NOTIFY_ACTIONS, captureFeedbackContext, createErrorTrail, notify, notifyKeys, screenshotProblem, unreadFeedback, MAX_SCREENSHOT_BYTES } from './notify'

type Call = { url: string; init: RequestInit }

function mockFetch(response: () => Response) {
  const calls: Call[] = []
  const fn = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(url), init: init ?? {} })
    return response()
  })
  return { fetch: fn as unknown as typeof fetch, calls }
}

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'content-type': status >= 400 ? 'application/problem+json' : 'application/json' } })

describe('notify preferences', () => {
  it('reads and patches the member’s own preferences', async () => {
    const m = mockFetch(() => json({}))
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    await notify.getPreferences(c)
    await notify.updatePreferences(c, { email: { alerts: false }, quiet_hours: { start: '21:00', end: '08:00' } })
    await notify.startPhoneVerification(c, '01711000123', 'bn')
    await notify.verifyPhone(c, '424242')
    await notify.removePhone(c)
    const [get, put, start, verify, del] = m.calls
    expect(get!.url).toBe('https://api.test/v1/notify/preferences')
    expect((get!.init.headers as Record<string, string>).Authorization).toBe('Bearer jwt')
    expect(put!.init.method).toBe('PUT')
    expect(JSON.parse(String(put!.init.body))).toEqual({ email: { alerts: false }, quiet_hours: { start: '21:00', end: '08:00' } })
    expect(start!.url).toBe('https://api.test/v1/notify/preferences/phone')
    expect(JSON.parse(String(start!.init.body))).toEqual({ phone: '01711000123', locale: 'bn' })
    expect(JSON.parse(String(verify!.init.body))).toEqual({ code: '424242' })
    expect(del!.init.method).toBe('DELETE')
  })

  it('surfaces phone_not_verified as a problem', async () => {
    const m = mockFetch(() => json({ type: 'urn:owletly:problem:phone_not_verified', title: 'Conflict', status: 409, code: 'phone_not_verified' }, 409))
    const c = createClient({ baseUrl: '', fetch: m.fetch })
    await expect(notify.updatePreferences(c, { sms: { alerts: true } })).rejects.toMatchObject({ status: 409, code: 'phone_not_verified' })
  })
})

describe('notify feedback', () => {
  it('sends a report idempotently and uploads the screenshot as a raw image', async () => {
    const m = mockFetch(() => json({ id: 'f1', status: 'new', created_at: 'x', screenshot_upload: '/v1/notify/feedback/f1/screenshot' }, 201))
    const c = createClient({ baseUrl: '', getToken: () => 'jwt', fetch: m.fetch })
    const ctx = captureFeedbackContext('console', { origin: 'https://app.owletly.com', pathname: '/orders/1' }, 'v0.7.0', 'bn')
    const created = await notify.sendFeedback(c, { text: 'It froze', severity: 'high', ...ctx })
    expect(created.id).toBe('f1')
    const blob = new Blob([new Uint8Array([0x89, 0x50, 0x4e, 0x47])], { type: 'image/png' })
    await notify.attachScreenshot(c, 'f/1', blob)
    const [post, put] = m.calls
    expect(post!.url).toBe('/v1/notify/feedback')
    expect((post!.init.headers as Record<string, string>)['Idempotency-Key']).toMatch(/^[0-9a-f-]{36}$/)
    expect(JSON.parse(String(post!.init.body))).toEqual({
      text: 'It froze', severity: 'high', app: 'console', page_url: 'https://app.owletly.com/orders/1', app_version: 'v0.7.0', locale: 'bn',
    })
    expect(put!.url).toBe('/v1/notify/feedback/f%2F1/screenshot')
    expect(put!.init.method).toBe('PUT')
    expect(put!.init.body).toBe(blob)
    expect((put!.init.headers as Record<string, string>)['Content-Type']).toBe('image/png')
  })

  it('drops query strings and hashes from the page context (tokens never leave)', () => {
    const ctx = captureFeedbackContext('checkout', { origin: 'https://pay.owletly.com', pathname: '/c/abc' })
    expect(ctx.page_url).toBe('https://pay.owletly.com/c/abc')
    expect(captureFeedbackContext('ops', { origin: 'x', pathname: '/' + 'a'.repeat(600) }).page_url!.length).toBe(500)
  })

  it('checks screenshots before upload', () => {
    expect(screenshotProblem({ type: 'image/png', size: 10 })).toBeNull()
    expect(screenshotProblem({ type: 'image/svg+xml', size: 10 })).toBe('unsupported_type')
    expect(screenshotProblem({ type: 'image/jpeg', size: MAX_SCREENSHOT_BYTES + 1 })).toBe('too_large')
    expect(screenshotProblem({ type: 'image/webp', size: 0 })).toBe('empty')
  })

  it('lists the delivery log with filters and keys queries', async () => {
    const m = mockFetch(() => json({ data: [], next_cursor: null }))
    const c = createClient({ baseUrl: '', fetch: m.fetch })
    await notify.listMessages(c, { channel: 'sms', status: 'failed', limit: 20 })
    expect(m.calls[0]!.url).toBe('/v1/notify/messages?channel=sms&status=failed&limit=20')
    expect(notifyKeys.messages({ channel: 'email' })).toEqual(['notify', 'messages', 'email', '', '', ''])
    expect(notify.screenshotPath('a b')).toBe('/v1/notify/feedback/a%20b/screenshot')
  })
})

describe('automatic feedback triage (D-1127)', () => {
  it('sends the recent errors with a report, reads the acknowledgement and clears the unread updates', async () => {
    const ack = { code: 'received', message: 'Thanks, we got your report.', at: '2026-12-11T04:00:00Z', unread: true }
    const m = mockFetch(() => json({ id: 'f1', status: 'new', created_at: 'x', screenshot_upload: '/s', ack, kind: 'bug', severity: 'high', area: 'sales', team: 'keeper' }, 201))
    const c = createClient({ baseUrl: '', fetch: m.fetch })
    const created = await notify.sendFeedback(c, { text: 'bKash charged twice', app: 'console', context: { recent_errors: [{ kind: 'api', status: 500, route: '/v1/sales/orders/1' }] } })
    expect(created.ack?.message).toContain('we got your report')
    expect(created.team).toBe('keeper')
    expect(JSON.parse(String(m.calls[0]!.init.body)).context.recent_errors[0]).toEqual({ kind: 'api', status: 500, route: '/v1/sales/orders/1' })
    await notify.markFeedbackSeen(c)
    expect(m.calls[1]!.url).toBe('/v1/notify/feedback/seen')
    expect(m.calls[1]!.init.method).toBe('POST')
    expect(unreadFeedback([{ update: { ...ack, code: 'received' } }, { update: { ...ack, unread: false, code: 'fixed' } }, {}])).toBe(1)
    expect(NOTIFY_ACTIONS.feedbackClusters).toBe('notify.feedback_clusters')
    expect(NOTIFY_ACTIONS.feedbackClusterUpdate).toBe('notify.feedback_cluster_update')
  })

  it('records failed calls (faults, not answers) with their request id and path only, and script errors', async () => {
    let t = 0
    const trail = createErrorTrail(3, () => new Date(Date.UTC(2026, 11, 11, 4, 0, t++)))
    const answers: Response[] = [
      new Response(JSON.stringify({ code: 'internal' }), { status: 500, headers: { 'X-Request-ID': 'req-1', 'content-type': 'application/problem+json' } }),
      new Response('{}', { status: 404 }),
      new Response('{}', { status: 200 }),
      new Response('nope', { status: 422 }),
    ]
    const inner = vi.fn(async () => answers.shift()!)
    const f = trail.fetch(inner as unknown as typeof fetch)
    const first = await f('https://api.owletly.com/v1/sales/orders/9?q=rahim@example.com', { method: 'post' })
    expect(first.status).toBe(500)
    expect(await first.json()).toEqual({ code: 'internal' }) // the body is still readable by the caller
    await f('/v1/crm/contacts/x')
    await f('/v1/ok')
    await f(new URL('https://api.owletly.com/v1/stock/products'), { method: 'PUT' })
    const failing = vi.fn(async () => {
      throw new TypeError('Failed to fetch')
    })
    await expect(trail.fetch(failing as unknown as typeof fetch)('/v1/pulse')).rejects.toThrow('Failed to fetch')
    const listeners: Record<string, (e: Event) => void> = {}
    const stop = trail.listen({ addEventListener: (k: string, fn: (e: Event) => void) => (listeners[k] = fn), removeEventListener: (k: string) => delete listeners[k] } as never)
    listeners.error!({ message: 'x is undefined' } as unknown as Event)
    stop()
    expect(listeners.error).toBeUndefined()
    const recent = trail.recent()
    expect(recent).toHaveLength(3) // the ring keeps the last three
    expect(recent[0]).toMatchObject({ kind: 'api', status: 422, method: 'PUT', route: '/v1/stock/products' })
    expect(recent[1]).toMatchObject({ kind: 'api', method: 'GET', route: '/v1/pulse', message: 'network error' })
    expect(recent[2]).toMatchObject({ kind: 'script', message: 'x is undefined' })
    trail.clear()
    expect(trail.recent()).toEqual([])
  })

  it('names a failed cross-origin call while online as api_unreachable_cross_origin (hosting-topology.md WEB-10)', async () => {
    const trail = createErrorTrail()
    const failing = vi.fn(async () => {
      throw new TypeError('Failed to fetch')
    }) as unknown as typeof fetch
    await expect(trail.fetch(failing)('https://api.owletly.com/v1/identity/me')).rejects.toThrow('Failed to fetch')
    await expect(trail.fetch(failing)('/v1/identity/me')).rejects.toThrow('Failed to fetch')
    const spy = vi.spyOn(globalThis.navigator, 'onLine', 'get').mockReturnValue(false)
    try {
      await expect(trail.fetch(failing)('https://api.owletly.com/v1/identity/me')).rejects.toThrow('Failed to fetch')
    } finally {
      spy.mockRestore()
    }
    const [cross, same, offline] = trail.recent()
    expect(cross).toMatchObject({ kind: 'api', route: '/v1/identity/me', code: 'api_unreachable_cross_origin', message: 'cross-origin request failed (CORS or CSP?)' })
    expect(same).toMatchObject({ message: 'network error' })
    expect(same!.code).toBeUndefined()
    expect(offline).toMatchObject({ message: 'network error' })
  })

  it('keeps the 500 with its code, request id and the path without the query', async () => {
    const trail = createErrorTrail()
    const inner = vi.fn(async () => new Response(JSON.stringify({ code: 'internal' }), { status: 503, headers: { 'X-Request-ID': 'req-9' } }))
    await trail.fetch(inner as unknown as typeof fetch)('https://api.owletly.com/v1/sales/orders/9?email=rahim@example.com', { method: 'post' })
    const [e] = trail.recent()
    expect(e).toMatchObject({ kind: 'api', status: 503, code: 'internal', request_id: 'req-9', method: 'POST', route: '/v1/sales/orders/9' })
    expect(JSON.stringify(e)).not.toContain('rahim')
  })
})
