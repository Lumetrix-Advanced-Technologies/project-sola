import { describe, expect, it, vi } from 'vitest'
import { createClient } from '../client'
import { connectMeta, META_DATA_DELETION_PATH, metaDataDeletionStatus, metaLoginOptions, metaNeedsAttention, parseMetaReturn, type MetaAsset } from './connectMeta'

function mockFetch(body: unknown = {}) {
  const calls: { url: string; init: RequestInit }[] = []
  const fn = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(url), init: init ?? {} })
    return new Response(JSON.stringify(body), { status: 200, headers: { 'content-type': 'application/json' } })
  })
  return { fetch: fn as unknown as typeof fetch, calls }
}

describe('connectMeta API', () => {
  it('builds paths, methods and bodies', async () => {
    const m = mockFetch()
    const c = createClient({ baseUrl: '', getToken: () => 'tok', fetch: m.fetch })
    await connectMeta.status(c)
    await connectMeta.start(c, 'facebook', '/apps/channels')
    await connectMeta.start(c, 'whatsapp')
    await connectMeta.completeFacebook(c, { state: 's', code: 'c', page_ids: ['111'] })
    await connectMeta.completeWhatsApp(c, { state: 's', code: 'c', waba_id: '3', phone_number_id: '2', pin: '123456' })
    await connectMeta.resubscribe(c, 'a1')
    await connectMeta.check(c)
    await connectMeta.disconnect(c, { all: true })
    await connectMeta.simulate(c, { asset_id: 'a1', text: 'hi' })
    expect(m.calls.map((x) => `${x.init.method} ${x.url}`)).toEqual([
      'GET /v1/connect/meta',
      'POST /v1/connect/meta/facebook/start',
      'POST /v1/connect/meta/whatsapp/start',
      'POST /v1/connect/meta/facebook/complete',
      'POST /v1/connect/meta/whatsapp/complete',
      'POST /v1/connect/meta/resubscribe',
      'POST /v1/connect/meta/check',
      'POST /v1/connect/meta/disconnect',
      'POST /v1/connect/meta/simulate',
    ])
    expect(JSON.parse(String(m.calls[1]?.init.body))).toEqual({ return_path: '/apps/channels' })
    expect(JSON.parse(String(m.calls[4]?.init.body))).toMatchObject({ waba_id: '3', phone_number_id: '2', pin: '123456' })
    expect(JSON.parse(String(m.calls[5]?.init.body))).toEqual({ asset_id: 'a1' })
  })
})

describe('connectMeta helpers', () => {
  it('parses the console return', () => {
    expect(parseMetaReturn('?meta=facebook&state=s1&code=SIMCODE.x')).toEqual({ result: 'consented', kind: 'facebook', state: 's1', code: 'SIMCODE.x' })
    expect(parseMetaReturn('?meta=whatsapp&state=s2&code=c&waba_id=3&phone_number_id=2&business_id=4')).toEqual({
      result: 'consented', kind: 'whatsapp', state: 's2', code: 'c', waba_id: '3', phone_number_id: '2', business_id: '4',
    })
    expect(parseMetaReturn('?meta=facebook&state=s3&error=access_denied')).toEqual({ result: 'denied', kind: 'facebook', state: 's3' })
    expect(parseMetaReturn('?connect=connected')).toEqual({ result: 'none' })
  })

  it('builds the FB.login options of a live start', () => {
    expect(metaLoginOptions({ config_id: '987', login_options: { extras: { setup: {} } } })).toEqual({
      config_id: '987', response_type: 'code', override_default_response_type: true, extras: { setup: {} },
    })
  })

  it('flags assets that need the owner', () => {
    const base: MetaAsset = {
      id: 'a', login_id: 'l', channel: 'messenger', account_id: '111', name: 'Page', status: 'active', token_hint: '••••abcd',
      token_valid: true, subscribed_fields: ['messages'], subscription_state: 'subscribed', registration_state: 'not_applicable', reauth_required: false,
    }
    const now = new Date('2026-12-04T06:00:00Z')
    expect(metaNeedsAttention(base, now)).toBe(false)
    expect(metaNeedsAttention({ ...base, reauth_required: true }, now)).toBe(true)
    expect(metaNeedsAttention({ ...base, subscription_state: 'failed' }, now)).toBe(true)
    expect(metaNeedsAttention({ ...base, channel: 'whatsapp', registration_state: 'pending', register_by: '2026-12-05T00:00:00Z' }, now)).toBe(true)
    expect(metaNeedsAttention({ ...base, channel: 'whatsapp', registration_state: 'pending', register_by: '2026-12-15T00:00:00Z' }, now)).toBe(false)
    expect(metaNeedsAttention({ ...base, status: 'disconnected', reauth_required: true }, now)).toBe(false)
  })
})

describe('Meta data deletion status', () => {
  it('reads the public status of a confirmation code', async () => {
    const calls: string[] = []
    const fetchFn = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
      calls.push(`${init?.method} ${String(url)}`)
      return new Response(JSON.stringify({ confirmation_code: 'ABC', status: 'completed' }), { status: 200, headers: { 'content-type': 'application/json' } })
    })
    const c = createClient({ baseUrl: '', getToken: () => null, fetch: fetchFn as unknown as typeof fetch })
    const st = await metaDataDeletionStatus(c, 'ABC 1')
    expect(st.status).toBe('completed')
    expect(calls).toEqual([`GET ${META_DATA_DELETION_PATH}/ABC%201`])
  })
})
