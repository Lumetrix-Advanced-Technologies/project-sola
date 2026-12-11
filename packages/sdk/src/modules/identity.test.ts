import { describe, expect, it, vi } from 'vitest'
import { createClient } from '../client'
import { identity, needsSecondStep } from './identity'

type Call = { url: string; init: RequestInit }

function mockFetch(...responses: Response[]) {
  const calls: Call[] = []
  const fn = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(url), init: init ?? {} })
    const next = responses.length > 1 ? responses.shift()! : responses[0]!
    return next.clone()
  })
  return { fetch: fn as unknown as typeof fetch, calls }
}

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })
const body = (c: Call) => JSON.parse(String(c.init.body))
const auth = (c: Call) => (c.init.headers as Record<string, string>).Authorization

// Two-step login (A-13, 2026-12-07): login may answer a challenge; loginMfa completes it (public, no token).
describe('identity two-step login', () => {
  it('login answers a challenge, loginMfa completes it on the public route', async () => {
    const m = mockFetch(
      json({ mfa_required: true, mfa_token: 'owletly_mfa_x', mfa_methods: ['totp', 'recovery_code'], expires_at: '2026-12-07T10:05:00Z' }),
      json({ access_token: 'jwt', token_type: 'Bearer', mfa: true }),
    )
    const c = createClient({ fetch: m.fetch, getToken: () => 'old' })
    const first = await identity.login(c, { email: 'ops@owletly.com', password: 'pw' })
    expect(needsSecondStep(first)).toBe(true)
    expect(first.token).toBe('')
    const s = await identity.loginMfa(c, { mfa_token: first.mfa_token!, code: '123456' })
    expect(m.calls[1]!.url).toBe('/public/v1/identity/auth/mfa')
    expect(auth(m.calls[1]!)).toBeUndefined()
    expect(body(m.calls[1]!)).toEqual({ mfa_token: 'owletly_mfa_x', code: '123456' })
    expect(needsSecondStep(s)).toBe(false)
    expect(s.token).toBe('jwt')
    expect(s.mfa).toBe(true)
  })

  it('set-up, enable, disable, recovery codes and password change use the authenticated routes', async () => {
    const m = mockFetch(
      json({ two_step_enabled: false }),
      json({ secret: 'S', otpauth_url: 'otpauth://totp/Owletly:a', issuer: 'Owletly', account: 'a' }),
      json({ recovery_codes: ['aaaa-bbbb-cccc'], session: { access_token: 'new', token_type: 'Bearer', mfa: true } }),
      json({ recovery_codes: ['dddd-eeee-ffff'] }),
      new Response(null, { status: 204 }),
      new Response(null, { status: 204 }),
    )
    const c = createClient({ fetch: m.fetch, getToken: () => 'jwt' })
    await identity.mfaStatus(c)
    await identity.totpSetup(c, { password: 'pw' })
    const en = await identity.totpEnable(c, { code: '123456' })
    expect(en.session.token).toBe('new')
    await identity.regenerateRecoveryCodes(c, { code: '654321' })
    await identity.totpDisable(c, { password: 'pw', recovery_code: 'dddd-eeee-ffff' })
    await identity.changePassword(c, { current_password: 'old-pass-1', new_password: 'new-pass-12' })
    expect(m.calls.map((x) => [x.init.method ?? 'GET', x.url])).toEqual([
      ['GET', '/v1/identity/mfa'],
      ['POST', '/v1/identity/mfa/totp/setup'],
      ['POST', '/v1/identity/mfa/totp/enable'],
      ['POST', '/v1/identity/mfa/recovery-codes'],
      ['POST', '/v1/identity/mfa/totp/disable'],
      ['POST', '/v1/identity/auth/change-password'],
    ])
    expect(m.calls.every((x) => auth(x) === 'Bearer jwt')).toBe(true)
  })
})
