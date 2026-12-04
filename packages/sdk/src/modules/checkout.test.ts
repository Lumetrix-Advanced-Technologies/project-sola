import { describe, expect, it, vi } from 'vitest'
import { createClient } from '../client'
import { checkout } from './checkout'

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

describe('checkout merchant settings (D-587: the merchant turns "Powered by owletly" off)', () => {
  it('PUTs only the keys it is given and returns the effective settings', async () => {
    const m = mockFetch(() => json({ settings: { show_powered_by: false } }))
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    const out = await checkout.updateSettings(c, { show_powered_by: false })
    expect(out.settings.show_powered_by).toBe(false)
    const [call] = m.calls
    expect(call!.url).toBe('https://api.test/v1/checkout/settings')
    expect(call!.init.method).toBe('PUT')
    expect(JSON.parse(String(call!.init.body))).toEqual({ show_powered_by: false })
  })

  it('surfaces an operator-only key as a problem', async () => {
    const m = mockFetch(() => json({ type: 'urn:owletly:problem:setting_operator_only', title: 'Forbidden', status: 403, code: 'setting_operator_only' }, 403))
    const c = createClient({ baseUrl: '', fetch: m.fetch })
    await expect(checkout.updateSettings(c, { show_powered_by: true })).rejects.toMatchObject({ status: 403, code: 'setting_operator_only' })
  })
})
