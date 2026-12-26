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

// BUG-0600: the shop's details and policies on its pages, and the shopper's consent before paying online.
describe('checkout shop site', () => {
  it('reads, changes and withdraws the shop content on the merchant side', async () => {
    const m = mockFetch(() => json({ complete: false, checklist: [], policies: [] }))
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    await checkout.shop(c)
    await checkout.shopTemplates(c, 'bn')
    await checkout.updateShopDetails(c, { legal_name: 'Dhaka Threads Ltd', address: '', phone: '', email: '' })
    await checkout.publishPolicy(c, 'refund', { body: 'Refunds within 7 working days.', source: 'template', reviewed: true })
    await checkout.withdrawPolicy(c, 'terms')
    expect(m.calls.map((x) => `${x.init.method ?? 'GET'} ${x.url}`)).toEqual([
      'GET https://api.test/v1/checkout/shop',
      'GET https://api.test/v1/checkout/shop/templates?lang=bn',
      'PUT https://api.test/v1/checkout/shop/details',
      'PUT https://api.test/v1/checkout/shop/policies/refund',
      'DELETE https://api.test/v1/checkout/shop/policies/terms',
    ])
    expect(JSON.parse(String(m.calls[3]!.init.body))).toEqual({ body: 'Refunds within 7 working days.', source: 'template', reviewed: true })
  })

  it('reads a policy and records the advance page consent without credentials', async () => {
    const m = mockFetch(() => json({ recorded: true, policies: [] }))
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    await checkout.policy(c, 'tok_1', 'privacy')
    // the versions the page showed (BUG-0600 review: a consent names the text the shopper was offered)
    await checkout.consent(c, 'tok_1', [{ kind: 'terms', version: 3 }])
    expect(m.calls.map((x) => `${x.init.method ?? 'GET'} ${x.url}`)).toEqual([
      'GET https://api.test/public/v1/checkout/links/tok_1/policies/privacy',
      'POST https://api.test/public/v1/checkout/links/tok_1/consent',
    ])
    expect(JSON.parse(String(m.calls[1]!.init.body))).toEqual({ accept_terms: true, accepted_policies: [{ kind: 'terms', version: 3 }] })
    for (const call of m.calls) expect(new Headers(call.init.headers).get('authorization')).toBeNull()
  })

  // D-1686: the shopper fraud-check notice the page shows goes with the consent; the option never reaches the request
  it('sends the notice version with the advance consent', async () => {
    const m = mockFetch(() => json({ recorded: true, policies: [] }))
    const c = createClient({ baseUrl: 'https://api.test', fetch: m.fetch })
    await checkout.consent(c, 'tok_1', [{ kind: 'terms', version: 3 }], { networkNoticeVersion: '2026-12-07' })
    expect(JSON.parse(String(m.calls[0]!.init.body))).toEqual({
      accept_terms: true,
      accepted_policies: [{ kind: 'terms', version: 3 }],
      network_notice_version: '2026-12-07',
    })
  })
})
