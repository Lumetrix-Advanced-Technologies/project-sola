import { describe, expect, it, vi } from 'vitest'
import { createClient } from '../client'
import { captureFeedbackContext, notify, notifyKeys, screenshotProblem, MAX_SCREENSHOT_BYTES } from './notify'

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
