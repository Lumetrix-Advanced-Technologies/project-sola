import { describe, expect, it } from 'vitest'
import { PLACEHOLDER } from './fixtures'
import { REDACTED, Scrubber, audit } from './scrub'

const JWT = 'eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyLTEiLCJ0aWQiOiJ0LTEifQ.c2lnbmF0dXJlLXNpZ25hdHVyZQ'
const ORIGIN = 'http://127.0.0.1:5193'
const TOKEN = 'AQGiZLTUdnNluF32TR4aZz-01WmbNkpKQ96HUSHFF414ax0lnhOrlnUYy_D09_HDJ4R35Ks'

describe('Scrubber', () => {
  const make = () => new Scrubber({ origins: [ORIGIN, 'http://127.0.0.1:8099'], secrets: ['Demo-0123456789abcdef'] })

  it('turns session tokens and bearer headers into the placeholder', () => {
    const s = make()
    expect(s.value({ access_token: JWT })).toEqual({ access_token: PLACEHOLDER.token })
    expect(s.string(`curl -H "Authorization: Bearer ${JWT}"`)).toBe(`curl -H "Authorization: Bearer ${PLACEHOLDER.token}"`)
    expect(s.string('Authorization: Bearer owletly_sk_live_abcdef123456')).toBe(`Authorization: Bearer ${PLACEHOLDER.token}`)
  })

  it('replaces signed link tokens with readable demo tokens, the same everywhere', () => {
    const s = make()
    s.collectLinkTokens([{ url: `${ORIGIN}/o/${TOKEN}` }, `GET /public/v1/checkout/orders/OrderTok_123456789`])
    expect(s.linkTokenCount).toBe(2)
    expect(s.string(`${ORIGIN}/o/${TOKEN}`)).toBe(`${PLACEHOLDER.origin}/o/demo-link-1`)
    expect(s.string(`GET /public/v1/checkout/links/${TOKEN}/quote`)).toBe('GET /public/v1/checkout/links/demo-link-1/quote')
    expect(s.string('/public/v1/checkout/orders/OrderTok_123456789/status')).toBe('/public/v1/checkout/orders/demo-order-1/status')
    expect(s.value({ token: TOKEN })).toEqual({ token: 'demo-link-1' })
  })

  it('never takes a placeholder in a quoted API path for a token (an ellipsis, {token}, a plain word)', () => {
    const s = make()
    s.collectLinkTokens([
      'shoppers return to <base>/public/v1/payments/return/… after the provider page',
      'GET /public/v1/checkout/links/{token}/quote and /public/v1/checkout/links/:token',
      'see /public/v1/checkout/orders/token/status',
    ])
    expect(s.linkTokenCount).toBe(0)
    expect(s.string('Stripe key (sk_test_… / rk_test_…), tokens_per_period')).toBe('Stripe key (sk_test_… / rk_test_…), tokens_per_period')
    s.collectLinkTokens('ends a sentence: /public/v1/payments/return/RetTok_0123456789.')
    expect(s.string('/public/v1/payments/return/RetTok_0123456789')).toBe('/public/v1/payments/return/demo-return-1')
  })

  it('leaves the word after "Bearer" in prose alone', () => {
    const s = make()
    expect(s.string('the Bearer token Steadfast sends with webhooks')).toBe('the Bearer token Steadfast sends with webhooks')
    expect(s.string('HTTP Bearer authentication')).toBe('HTTP Bearer authentication')
    expect(audit('{"description":"Bearer token Steadfast sends"}')).toEqual([])
  })

  it('keeps the payment simulator’s token shape', () => {
    const s = make()
    s.collectLinkTokens(`${ORIGIN}/pay/sim/sim_eyJwYXlsb2FkIjoxfQ.abcDEF123`)
    expect(s.string('/pay/sim/sim_eyJwYXlsb2FkIjoxfQ.abcDEF123')).toBe('/pay/sim/sim_demo1.demo')
  })

  it('removes local hosts, service URLs and home directories', () => {
    const s = make()
    expect(s.string('http://127.0.0.1:8099/v1/x')).toBe(`${PLACEHOLDER.origin}/v1/x`)
    expect(s.string('brain at http://localhost:8090/health')).toBe('brain at https://demo.invalid/health')
    expect(s.string('postgres://owletly:owletly@localhost:55432/owletly_demo_rec?sslmode=disable')).toBe('postgres://demo.invalid')
    expect(s.string('nats://localhost:54222')).toBe('nats://demo.invalid')
    expect(s.string('/home/someone/WORK/repo/kb')).toBe('/srv/owletly/WORK/repo/kb')
    expect(s.string('listening on localhost:8080')).toBe('listening on demo.invalid')
  })

  it('masks keys and secrets, and every value under a secret-looking field', () => {
    const s = make()
    expect(s.string('owletly_sk_live_9f8e7d6c5b4a')).toBe('owletly_sk_demo_000000000001')
    expect(s.string('owletly_sk_live_9f8e7d6c5b4a again')).toBe('owletly_sk_demo_000000000001 again')
    expect(s.string('whsec_AbC123xyz')).toBe('whsec_demo')
    expect(s.string('sk_live_51AbCdEf')).toBe('sk_live_demo')
    expect(s.value({ client_secret: 'abc', webhook: { signing_secret: 'xyz' }, password_set: true, recovery_codes: ['a1', 'b2'] })).toEqual({
      client_secret: REDACTED,
      webhook: { signing_secret: REDACTED },
      password_set: true,
      recovery_codes: [REDACTED, REDACTED],
    })
    expect(s.string('seed password Demo-0123456789abcdef')).toBe(`seed password ${REDACTED}`)
  })

  it('keeps the settings schema of a secret (an object under a secret field is metadata)', () => {
    const s = make()
    const schema = { app_secret: { type: 'string', format: 'password', description: 'bKash app secret' }, credentials: [{ path: 'bkash.app_key' }] }
    expect(s.value(schema)).toEqual(schema)
    expect(s.value({ credentials: { api_key: 'live-key-123' } })).toEqual({ credentials: { api_key: REDACTED } })
  })

  it('keeps reserved test addresses and replaces real-looking ones consistently', () => {
    const s = make()
    expect(s.string('owner@dhakathreads.test')).toBe('owner@dhakathreads.test')
    expect(s.string('ops@owletly.local')).toBe('ops@owletly.local')
    expect(s.string('farhana.akter@example.com')).toBe('farhana.akter@example.com')
    expect(s.string('support@owletly.com')).toBe('support@owletly.com')
    expect(s.string('Mail Someone.Real@Gmail.com')).toBe('Mail user1@example.test')
    expect(s.string('someone.real@gmail.com and boss@company.com.bd')).toBe('user1@example.test and user2@example.test')
  })

  it('replaces phone numbers with numbers no operator issues, in the spelling they came in', () => {
    const s = make()
    expect(s.string('+8801711500001')).toBe('+8801000000001')
    expect(s.string('01711500001')).toBe('01000000001')
    expect(s.string('8801711500001')).toBe('8801000000001')
    expect(s.string('+880 1711-500001')).toBe('+8801000000001')
    expect(s.string('call 01812345678 or +8801712345678')).toBe('call 01000000002 or +8801000000003')
    expect(s.string('+254712345678')).toBe('+12025550100')
  })

  it('leaves ids, order numbers, amounts and timestamps alone', () => {
    const s = make()
    for (const v of ['01a264b4-d476-7365-b85d-f64d1e1a673f', 'SO-2026-000066', '1784140002304038', '2026-12-11T10:45:02.196373Z', 'DT-JKT-001', '01711500001x'])
      expect(s.string(v)).toBe(v)
    expect(s.value({ amount_minor: 13000, ok: true, n: null })).toEqual({ amount_minor: 13000, ok: true, n: null })
  })

  it('moves IP addresses into the documentation ranges', () => {
    const s = make()
    expect(s.string('from 10.1.2.3 and 10.1.2.3')).toBe('from 203.0.113.1 and 203.0.113.1')
    expect(s.string('198.51.100.7')).toBe('198.51.100.7')
    expect(s.value({ ip: '127.0.0.1' })).toEqual({ ip: '203.0.113.2' })
    expect(s.value({ ip: '::1' })).toEqual({ ip: '2001:db8::1' })
  })

  it('turns a local URL a preview cut short into the demo’s origin, and leaves other cut URLs alone', () => {
    const s = make()
    expect(s.string('pay cash on delivery: http://127…')).toBe(`pay cash on delivery: ${PLACEHOLDER.origin}…`)
    expect(s.string('link: http://127.0.0.1:80…')).toBe(`link: ${PLACEHOLDER.origin}…`)
    expect(s.string('link: http://localh…')).toBe(`link: ${PLACEHOLDER.origin}…`)
    expect(s.string('see https://owletly.com/pri…')).toBe('see https://owletly.com/pri…')
    expect(s.string('a cut public IP http://10.2…')).toBe('a cut public IP http://10.2…')
  })

  it('drops Owletly’s own costs from an operator’s note', () => {
    const s = make()
    const note =
      'SMS 8 tokens in Bangladesh (Tk 0.80; Owletly pays Tk 0.31-0.64 an SMS, so 5 tokens could lose money); no per-reply price is quoted.'
    expect(s.string(note)).toBe('SMS 8 tokens in Bangladesh (Tk 0.80); no per-reply price is quoted.')
    expect(s.string('SMS 8 tokens (Owletly pays Tk 0.31-0.64 an SMS).')).toBe('SMS 8 tokens.')
    expect(s.value({ note: 'WhatsApp 6 tokens, costs Owletly Tk 0.40; promotion 112' })).toEqual({ note: 'WhatsApp 6 tokens; promotion 112' })
    expect(s.string('Owletly’s own messages to you are free')).toBe('Owletly’s own messages to you are free')
  })

  it('maps each app’s origin to its path on the demo site', () => {
    const s = new Scrubber({ origins: ['http://127.0.0.1:5293', ['http://127.0.0.1:5291', `${PLACEHOLDER.origin}/app`], ['http://localhost:5173', `${PLACEHOLDER.origin}/app`]] })
    expect(s.string('http://127.0.0.1:5291/billing')).toBe(`${PLACEHOLDER.origin}/app/billing`)
    expect(s.string('http://localhost:5173/payments/providers')).toBe(`${PLACEHOLDER.origin}/app/payments/providers`)
    expect(s.string('http://127.0.0.1:5293/o/x1234')).toBe(`${PLACEHOLDER.origin}/o/x1234`)
  })
})

describe('audit', () => {
  it('passes a scrubbed fixture', () => {
    const s = new Scrubber({ origins: [ORIGIN] })
    const text = JSON.stringify(s.value({ access_token: JWT, phone: '+8801711500001', email: 'x@gmail.com', url: `${ORIGIN}/o/${TOKEN}` }))
    expect(audit(text)).toEqual([])
  })

  it('finds what a scrub missed', () => {
    const findings = audit(
      JSON.stringify({ a: JWT, b: 'localhost:8080', c: '+8801711500001', d: 'owletly_sk_live_123456789', e: 'me@gmail.com', f: 'postgres://u:p@db/x', g: '/home/alice/x' }),
      { secrets: ['very-secret-value'], forbidden: ['alice'] },
    )
    expect(findings.map((f) => f.split(':')[0])).toEqual(
      expect.arrayContaining(['a JWT', 'an owletly API key', 'a local host', 'a service URL', 'a home directory', 'a Bangladesh mobile number', 'a webmail address', 'the word “alice”']),
    )
    expect(audit('{"x":"very-secret-value"}', { secrets: ['very-secret-value'] })).toEqual(['one of the run’s secrets'])
  })

  it('finds Owletly’s own costs and a local URL cut short', () => {
    const findings = audit(JSON.stringify({ note: '(Tk 0.80; Owletly pays Tk 0.31-0.64 an SMS)', preview: 'pay on delivery: http://127…' }))
    expect(findings.map((f) => f.split(':')[0])).toEqual(['Owletly’s own costs', 'a local URL cut short'])
    expect(audit(JSON.stringify({ preview: `pay on delivery: ${PLACEHOLDER.origin}…`, link: 'https://owletly.com/pri…' }))).toEqual([])
  })
})
