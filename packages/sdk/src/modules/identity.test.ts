import { describe, expect, it, vi } from 'vitest'
import { createClient } from '../client'
import { branchScopeOf, identity, identityKeys, needsEmailVerification, needsSecondStep, signupWaitlisted, suspendedSignIn } from './identity'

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

// Email verification and password reset by emailed link (beta E1 and E2, 2026-12-23): public routes, no token sent.
describe('identity email verification and password reset', () => {
  it('a sign-up without a token asks for the emailed link', async () => {
    const m = mockFetch(
      json({ token_type: 'Bearer', expires_at: '', email_verification_required: true, user: { id: 'u1', email: 'a@b.test', email_verified: false }, tenant: { id: 't1', slug: 's', name: 'S', roles: ['owner'] }, roles: ['owner'], tenants: [] }, 201),
    )
    const c = createClient({ fetch: m.fetch })
    const s = await identity.signup(c, { tenant_name: 'S', slug: 's', email: 'a@b.test', password: 'long-enough-pass', name: 'A' })
    expect(needsEmailVerification(s)).toBe(true)
    expect(s.token).toBe('')
    expect(needsEmailVerification({ access_token: 'jwt' })).toBe(false)
  })

  it('verify, resend, forgot and reset use the public routes without a token', async () => {
    const m = mockFetch(
      json({ verified: true, email: 'a@b.test' }),
      json({ accepted: true }, 202),
      json({ accepted: true }, 202),
      new Response(null, { status: 204 }),
    )
    const c = createClient({ fetch: m.fetch, getToken: () => 'stale' })
    const v = await identity.verifyEmail(c, { token: 'tok-1' })
    expect(v).toEqual({ verified: true, email: 'a@b.test' })
    const r = await identity.resendVerification(c, { email: 'a@b.test' })
    expect(r.accepted).toBe(true)
    const f = await identity.forgotPassword(c, { email: 'a@b.test' })
    expect(f.accepted).toBe(true)
    await identity.resetPassword(c, { token: 'tok-2', password: 'a quiet owl at dawn' })
    expect(m.calls.map((x) => [x.init.method ?? 'GET', x.url])).toEqual([
      ['POST', '/public/v1/identity/auth/verify-email'],
      ['POST', '/public/v1/identity/auth/resend-verification'],
      ['POST', '/public/v1/identity/auth/forgot'],
      ['POST', '/public/v1/identity/auth/reset'],
    ])
    for (const call of m.calls) expect(auth(call)).toBeUndefined()
    expect(body(m.calls[0]!)).toEqual({ token: 'tok-1' })
    expect(body(m.calls[3]!)).toEqual({ token: 'tok-2', password: 'a quiet owl at dawn' })
  })
})

// Public sign-up and the owner two-step policy (beta E3 and E4, 2026-12-23).
describe('identity public sign-up', () => {
  it('reads what the sign-up page may offer and joins the waiting list without a token', async () => {
    const m = mockFetch(
      json({ open: true, invite_only: false, countries: [{ code: 'BD', name: 'Bangladesh' }, { code: 'AU', name: 'Australia' }], terms_version: '2026-12-23', password_min_length: 10 }),
      json({ accepted: true }, 202),
    )
    const c = createClient({ fetch: m.fetch, getToken: () => 'stale' })
    const info = await identity.signupInfo(c)
    expect(info.countries.map((x) => x.code)).toEqual(['BD', 'AU'])
    expect(info.terms_version).toBe('2026-12-23')
    const r = await identity.joinWaitlist(c, { email: 'amina@nairobi-shop.test', country: 'KE', tenant_name: 'Nairobi Shop' })
    expect(r.accepted).toBe(true)
    expect(m.calls.map((x) => [x.init.method ?? 'GET', x.url])).toEqual([
      ['GET', '/public/v1/identity/signup'],
      ['POST', '/public/v1/identity/waitlist'],
    ])
    for (const call of m.calls) expect(auth(call)).toBeUndefined()
    expect(body(m.calls[1]!)).toEqual({ email: 'amina@nairobi-shop.test', country: 'KE', tenant_name: 'Nairobi Shop' })
  })

  it('a sign-up while invite-only answers the waiting list, not a session', async () => {
    const m = mockFetch(json({ accepted: true, waitlisted: true, reason: 'access_allowlist' }, 202))
    const c = createClient({ fetch: m.fetch })
    const s = await identity.signup(c, { tenant_name: 'S', slug: 's', email: 'a@b.test', password: 'long-enough-pass', name: 'A', country: 'BD', accepted_terms_version: '2026-12-23' })
    expect(signupWaitlisted(s)).toBe(true)
    expect(needsEmailVerification(s)).toBe(false)
    expect(s.token).toBe('')
    expect(body(m.calls[0]!).accepted_terms_version).toBe('2026-12-23')
    expect(signupWaitlisted({ access_token: 'jwt' })).toBe(false)
  })

  it('accepts the terms version in force on the authenticated API', async () => {
    const m = mockFetch(new Response(null, { status: 204 }))
    const c = createClient({ fetch: m.fetch, getToken: () => 'jwt' })
    await identity.acceptTerms(c, { version: '2027-01-10' })
    expect(m.calls[0]!.url).toBe('/v1/identity/terms/accept')
    expect(auth(m.calls[0]!)).toBe('Bearer jwt')
    expect(body(m.calls[0]!)).toEqual({ version: '2027-01-10' })
  })
})

// Beta E17: the workspace's activity log is a cursor page on the authenticated API, filtered by actor and action.
describe('identity activity log', () => {
  it('lists the page with its filters and cursor, and carries only who, what, which and when', async () => {
    const row = { id: 'a1', at: '2026-12-23T10:00:00Z', actor: { type: 'user', id: 'u1', name: 'Nusrat' }, action: 'identity.api_key.created', resource: 'identity.api_key', resource_id: 'k1' }
    const m = mockFetch(json({ data: [row], next_cursor: 'c2' }), json({ data: [], next_cursor: null }))
    const c = createClient({ fetch: m.fetch, getToken: () => 'jwt' })
    const first = await identity.listAudit(c, { limit: 50, actor: 'u1', action: 'identity.' })
    expect(first.data).toEqual([row])
    expect(first.next_cursor).toBe('c2')
    const url = new URL(m.calls[0]!.url, 'http://x')
    expect(url.pathname).toBe('/v1/identity/audit')
    expect(url.searchParams.get('limit')).toBe('50')
    expect(url.searchParams.get('actor')).toBe('u1')
    expect(url.searchParams.get('action')).toBe('identity.')
    expect(auth(m.calls[0]!)).toBe('Bearer jwt')
    const second = await identity.listAudit(c, { cursor: first.next_cursor })
    expect(new URL(m.calls[1]!.url, 'http://x').searchParams.get('cursor')).toBe('c2')
    expect(second.next_cursor).toBeNull()
    expect(identityKeys.audit({ actor: 'u1' })).toEqual(['identity', 'audit', { actor: 'u1' }])
  })
})

// Branch-scoped roles (public beta, B2): members and keys carry `branch_ids` (null = every branch), the invite and
// the patch send them, and /me says which branches the session reaches.
describe('identity branch-scoped roles', () => {
  it('invites and patches a member with branches, and clears them with []', async () => {
    const member = { id: 'u2', user_id: 'u2', email: 'till@shop.test', name: 'Till', roles: ['cashier'], branch_ids: ['b-ctg'], created_at: '', last_login_at: null, disabled_at: null }
    const m = mockFetch(json({ member, created: true }, 201), json({ ...member, roles: ['branch_manager'], branch_ids: ['b-ctg', 'b-main'] }), json({ ...member, branch_ids: null }))
    const c = createClient({ fetch: m.fetch, getToken: () => 't' })
    const inv = await identity.inviteUser(c, { email: 'till@shop.test', name: 'Till', roles: ['cashier'], branch_ids: ['b-ctg'] })
    expect(body(m.calls[0]!)).toMatchObject({ roles: ['cashier'], branch_ids: ['b-ctg'] })
    expect(inv.member.branch_ids).toEqual(['b-ctg'])
    const widened = await identity.updateUser(c, 'u2', { roles: ['branch_manager'], branch_ids: ['b-ctg', 'b-main'] })
    expect(m.calls[1]!.init.method).toBe('PATCH')
    expect(body(m.calls[1]!)).toEqual({ roles: ['branch_manager'], branch_ids: ['b-ctg', 'b-main'] })
    expect(widened.branch_ids).toHaveLength(2)
    const cleared = await identity.updateUser(c, 'u2', { branch_ids: [] })
    expect(body(m.calls[2]!)).toEqual({ branch_ids: [] })
    expect(cleared.branch_ids).toBeNull()
  })

  it('reads the session\'s branches from /me (null = every branch) and limits a key to branches', async () => {
    const m = mockFetch(
      json({ user: { id: 'u1' }, api_key: null, tenant: null, tenants: [], roles: ['cashier'], permissions: ['pos.sell'], platform_admin: false, modules: [], branch_ids: ['b-ctg'] }),
      json({ user: { id: 'u1' }, api_key: null, tenant: null, tenants: [], roles: ['owner'], permissions: ['*'], platform_admin: false, modules: [] }),
      json({ api_key: { id: 'k1', name: 'till', prefix: 'owletly_sk_x', roles: ['viewer'], branch_ids: ['b-ctg'], created_by: 'u1', created_at: '', last_used_at: null, revoked_at: null }, secret: 'owletly_sk_x.s' }, 201),
    )
    const c = createClient({ fetch: m.fetch, getToken: () => 't' })
    expect(branchScopeOf(await identity.me(c))).toEqual(['b-ctg'])
    expect(branchScopeOf(await identity.me(c))).toBeNull()
    expect(branchScopeOf(undefined)).toBeNull()
    const key = await identity.createApiKey(c, { name: 'till', roles: ['viewer'], branch_ids: ['b-ctg'] })
    expect(body(m.calls[2]!)).toMatchObject({ branch_ids: ['b-ctg'] })
    expect(key.api_key.branch_ids).toEqual(['b-ctg'])
  })
})
