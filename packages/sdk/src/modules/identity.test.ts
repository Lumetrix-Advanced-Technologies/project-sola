import { describe, expect, it, vi } from 'vitest'
import { createClient } from '../client'
import { identity, needsSecondStep, suspendedSignIn } from './identity'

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

// AI-assistant sign-in (NEW-27, P2q): the console's consent screen reads the request and posts the decision.
describe('identity AI-assistant consent', () => {
  it('reads the request and posts the decision on the authenticated API', async () => {
    const m = mockFetch(
      json({ id: 'req_1', client: { client_id: 'owletly_cl_x', name: 'Claude', kind: 'dynamic' }, redirect_host: 'claude.ai', local_redirect: false,
        scopes: [], workspace: { id: 't', slug: 'shop', name: 'Shop', roles: ['owner'] }, default_role: 'sales', roles: [], resource: 'https://api.owletly.com/mcp',
        expires_at: '2026-12-07T10:10:00Z', notes: [] }),
      json({ redirect_to: 'https://claude.ai/api/mcp/auth_callback?code=owletly_ac_x&state=s&iss=https%3A%2F%2Fapi.owletly.com' }),
    )
    const c = createClient({ fetch: m.fetch, getToken: () => 'jwt' })
    const req = await identity.getConsentRequest(c, 'req_1/x')
    expect(m.calls[0]!.url).toBe('/v1/identity/oauth/requests/req_1%2Fx')
    expect(req.default_role).toBe('sales')
    const out = await identity.decideConsent(c, 'req_1', { approve: true, scopes: ['mcp:read'] })
    expect(m.calls[1]!.init.method).toBe('POST')
    expect(auth(m.calls[1]!)).toBe('Bearer jwt')
    expect(body(m.calls[1]!)).toEqual({ approve: true, scopes: ['mcp:read'] })
    expect(new URL(out.redirect_to).searchParams.get('code')).toBe('owletly_ac_x')
  })

  it('creates a key without roles (the server defaults to Sales, NEW-18)', async () => {
    const m = mockFetch(json({ api_key: { id: 'k', roles: ['sales'], kind: 'api_key', full_access: false }, secret: 'owletly_sk_x' }, 201))
    const c = createClient({ fetch: m.fetch, getToken: () => 'jwt' })
    const out = await identity.createApiKey(c, { name: 'Claude' })
    expect(body(m.calls[0]!)).toEqual({ name: 'Claude' })
    expect(out.api_key.roles).toEqual(['sales'])
  })
})

// BUG-0438: the owner of a suspended workspace gets 403 tenant_suspended with where to pay, never a session.
describe('identity suspended-workspace sign-in', () => {
  it('reads the workspace and the pay link from the refused login', async () => {
    const m = mockFetch(
      json(
        {
          type: 'about:blank', title: 'Forbidden', status: 403, code: 'tenant_suspended', detail: 'workspace Shop is suspended',
          workspace: 'shop', pay_url: 'https://api.owletly.test/public/v1/billing/pay/t', pay_via: 'pay_link',
          invoice_number: 'OWL-BD-2026-000042', amount: { minor: 499000, currency: 'BDT' },
        },
        403,
      ),
    )
    const c = createClient({ fetch: m.fetch, retries: 0 })
    const err = await identity.login(c, { email: 'owner@shop.test', password: 'pw' }).then(
      () => null,
      (e: unknown) => e,
    )
    expect(suspendedSignIn(err)).toEqual({
      workspace: 'shop',
      pay_url: 'https://api.owletly.test/public/v1/billing/pay/t',
      pay_via: 'pay_link',
      invoice_number: 'OWL-BD-2026-000042',
      amount: { minor: 499000, currency: 'BDT' },
    })
  })

  it('is null for any other refusal, and has no link for a suspension by the Owletly team', async () => {
    const refuse = (b: object, status = 403) => createClient({ fetch: mockFetch(json({ type: 'about:blank', title: 'x', status, ...b }, status)).fetch, retries: 0 })
    const fail = (c: ReturnType<typeof createClient>) => identity.login(c, { email: 'a@b.test', password: 'pw' }).then(() => null, (e: unknown) => e)
    expect(suspendedSignIn(await fail(refuse({ code: 'no_workspace' })))).toBeNull()
    expect(suspendedSignIn(await fail(refuse({ code: 'invalid_credentials' }, 401)))).toBeNull()
    expect(suspendedSignIn(new Error('x'))).toBeNull()
    const s = suspendedSignIn(await fail(refuse({ code: 'tenant_suspended', workspace: 'shop' })))
    expect(s).toEqual({ workspace: 'shop', pay_url: undefined, pay_via: undefined, invoice_number: undefined, amount: undefined })
    // the link is rendered as an anchor: anything but a web address is dropped
    for (const pay_url of ['javascript:alert(1)', 'data:text/html,x', '//evil.test/x']) {
      expect(suspendedSignIn(await fail(refuse({ code: 'tenant_suspended', workspace: 'shop', pay_url })))?.pay_url).toBeUndefined()
    }
  })

  it('an owner with another workspace gets the suspended one listed apart, and switching to it says where to pay', async () => {
    const shop = { id: 't-shop', slug: 'shop', name: 'Shop', roles: ['owner'] }
    const m = mockFetch(
      json({ access_token: 'jwt', token_type: 'Bearer', tenant: { id: 't-other', slug: 'other', name: 'Other', roles: ['owner'] }, tenants: [], suspended_workspaces: [shop] }),
      json({ type: 'about:blank', title: 'Forbidden', status: 403, code: 'tenant_suspended', workspace: 'shop', pay_url: 'https://api.owletly.test/public/v1/billing/pay/t', pay_via: 'pay_link' }, 403),
    )
    const c = createClient({ fetch: m.fetch, getToken: () => 'jwt', retries: 0 })
    const signedIn = await identity.login(c, { email: 'owner@shop.test', password: 'pw' })
    expect(signedIn.suspended_workspaces).toEqual([shop])
    const err = await identity.switchTenant(c, shop.id).then(
      () => null,
      (e: unknown) => e,
    )
    expect(body(m.calls[1]!)).toEqual({ tenant_id: 't-shop' })
    expect(suspendedSignIn(err)).toMatchObject({ workspace: 'shop', pay_url: 'https://api.owletly.test/public/v1/billing/pay/t', pay_via: 'pay_link' })
  })

  // BUG-0987: the refusal lists every suspended workspace of the owner, so a sign-in by slug can reach each one
  it('reads the owner\'s suspended workspaces and drops what is not one', async () => {
    const old = { id: 't-old', slug: 'old', name: 'Old', roles: ['owner'] }
    const shop = { id: 't-shop', slug: 'shop', name: 'Shop', roles: ['owner'] }
    const c = createClient({
      fetch: mockFetch(
        json({ type: 'about:blank', title: 'Forbidden', status: 403, code: 'tenant_suspended', workspace: 'shop', pay_url: 'https://api.owletly.test/public/v1/billing/pay/t', suspended_workspaces: [old, shop, 'x', null, { slug: '' }] }, 403),
      ).fetch,
      retries: 0,
    })
    const err = await identity.login(c, { email: 'owner@shop.test', password: 'pw' }).then(
      () => null,
      (e: unknown) => e,
    )
    expect(suspendedSignIn(err)?.suspended_workspaces).toEqual([old, shop])
  })
})
