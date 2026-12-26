/**
 * identity — tenants, users, roles, API keys, the workspace company (contract §1, §10).
 *
 * Paths and shapes match services/core/internal/modules/identity (http.go, domain.go, service.go):
 * public endpoints at /public/v1/identity/auth/* (no auth), the rest at /v1/identity/* (tenant from the
 * credential, never from the URL). Keep function names stable — apps call these, not raw paths.
 */
import type { RequestOptions, OwletlyClient } from '../client'
import { ProblemError } from '../problem'
import type { ID, List, Page, Role, Timestamp } from '../types'
import type { AcceptTermsInput, Accepted, ApiKey, AuditEvent, ChangePasswordInput, Company, ConsentDecision, ConsentRequest, ConsentResult, CountryPackSummary, CreatedApiKey, EmailInput, InviteResult, InviteUserInput, LoginInput, Me, Member, MfaLoginInput, MfaStatus, ResetPasswordInput, RoleInfo, SignupInfo, SignupInput, SwitchTenantInput, TenantMembership, TotpSetup, UpdateUserInput, User, VerifiedEmail, VerifyEmailInput, WaitlistInput } from '../generated/identity.generated'
export type * from '../generated/identity.generated'

type Opts = Omit<RequestOptions, 'body' | 'query'>

/** The current workspace in GET /me. */
export interface Tenant {
  id: ID
  slug: string
  name: string
  country: string
  currency: string
  timezone: string
  locale: string
  /** Not returned by GET /me today (ops owns plans); kept optional for older callers. */
  plan?: string
  status?: string
  /** The workspace's country pack (ADR-0019 / ADR-0021): which payment screens to show. Never branch on `country`. */
  pack: CountryPackSummary
}

/** Returned by login, signup and switch-tenant (identity `Session`). Store `access_token` with AuthStore.setToken. */
export interface AuthResult {
  access_token: string
  token_type: 'Bearer'
  expires_at: Timestamp
  user: User
  /** The tenant the token is scoped to (null for platform-only admins). */
  tenant: TenantMembership | null
  /** Roles in `tenant`. */
  roles: Role[]
  tenants: TenantMembership[]
  /**
   * The suspended workspaces this person owns (never in `tenants`: no session reaches them). Switching to one answers 403
   * `tenant_suspended` with where to pay (`suspendedSignIn`). Added 2026-12-12 (BUG-0438); optional for older servers.
   */
  suspended_workspaces?: TenantMembership[]
  /**
   * @deprecated alias of `access_token`, filled in by the SDK (the server never sends it). Older console
   * code reads `token`; new code should read `access_token`.
   */
  token: string
  /** The session passed two-step login (added 2026-12-07). */
  mfa?: boolean
  /**
   * Set (with `mfa_token`, and no `access_token`) when the account uses two-step login: complete the sign-in with
   * `identity.loginMfa` (a TOTP code or a recovery code) before the token expires (`expires_at`, 5 minutes).
   */
  mfa_required?: boolean
  mfa_token?: string
  mfa_methods?: Array<'totp' | 'recovery_code'>
  /**
   * Set (with no `access_token`) by a sign-up: the owner confirms the address with the link Owletly emailed
   * (`identity.verifyEmail`), then signs in. Show "check your inbox" (`/verify`), never a console. Added 2026-12-23 (beta E1).
   */
  email_verification_required?: boolean
  /**
   * Set (202, with no `access_token` and no `user`) by a sign-up while Owletly is invite-only (the console access list,
   * A-14): nothing was created; the address went to the waiting list for the Owletly team (`reason` "access_allowlist").
   * Added 2026-12-23 (beta E3).
   */
  waitlisted?: boolean
  accepted?: boolean
  reason?: string
}

/** True when a sign-up answer asks for the emailed link rather than opening the console. */
export function needsEmailVerification(r: Pick<AuthResult, 'email_verification_required' | 'access_token'>): boolean {
  return r.email_verification_required === true && !r.access_token
}

/** True when a sign-up answer says the address joined the waiting list instead of a workspace being created. */
export function signupWaitlisted(r: Pick<AuthResult, 'waitlisted' | 'access_token'>): boolean {
  return r.waitlisted === true && !r.access_token
}

/** True when a login answer is a two-step challenge rather than a session. */
export function needsSecondStep(r: Pick<AuthResult, 'mfa_required' | 'access_token'>): boolean {
  return r.mfa_required === true && !r.access_token
}

/**
 * The OWNER of a suspended workspace gets no session for it (every /v1 route of a suspended workspace answers 403
 * `tenant_suspended`): login, the two-step step and switch-tenant answer 403 `tenant_suspended` with these problem
 * members instead (BUG-0438, 2026-12-12). Other members keep `no_workspace` / `not_a_member`. An owner who also has an
 * active workspace signs in to that one, with the suspended ones in `suspended_workspaces`: switch to one to get this.
 */
export interface SuspendedSignIn {
  /** The workspace's slug. */
  workspace: string
  /**
   * How to pay what billing suspended it for: the same link as the suspension notice. Absent when billing did not
   * suspend it (the Owletly team did) or cannot say how to pay: write to support.
   */
  pay_url?: string
  /** pay_link: Owletly's pay link (bKash or Nagad); confirm_card: confirm a card payment (3-D Secure); card_portal: update the card. */
  pay_via?: 'pay_link' | 'confirm_card' | 'card_portal' | (string & {})
  invoice_number?: string
  /** What the payer pays, in minor units. */
  amount?: { minor: number; currency: string }
  /**
   * Every workspace the owner has that is suspended, oldest first (as the session's `suspended_workspaces`): a sign-in
   * with `tenant_slug` reaches each one's refusal. A sign-in without one names the oldest that billing can link a payment
   * for, else the oldest (BUG-0987, 2026-12-18). Absent from a platform admin's refusal and from older servers.
   */
  suspended_workspaces?: TenantMembership[]
}

/** The suspended workspace behind a refused sign-in (403 `tenant_suspended`), else null. */
export function suspendedSignIn(err: unknown): SuspendedSignIn | null {
  if (!(err instanceof ProblemError) || err.status !== 403 || err.code !== 'tenant_suspended') return null
  const p = err.problem
  const str = (v: unknown) => (typeof v === 'string' && v !== '' ? v : undefined)
  const a = p.amount as { minor?: unknown; currency?: unknown } | undefined
  const url = str(p.pay_url)
  return {
    workspace: str(p.workspace) ?? '',
    // rendered as a link: only a web address (never javascript: or data:)
    pay_url: url && /^https?:\/\//i.test(url) ? url : undefined,
    pay_via: str(p.pay_via),
    invoice_number: str(p.invoice_number),
    amount: a && typeof a.minor === 'number' && typeof a.currency === 'string' ? { minor: a.minor, currency: a.currency } : undefined,
    suspended_workspaces: Array.isArray(p.suspended_workspaces) ? (p.suspended_workspaces as unknown[]).filter(isWorkspace) : undefined,
  }
}

/** A workspace in a refusal's `suspended_workspaces`; anything without a slug is dropped. */
function isWorkspace(w: unknown): w is TenantMembership {
  const slug = typeof w === 'object' && w !== null ? (w as { slug?: unknown }).slug : undefined
  return typeof slug === 'string' && slug !== ''
}

/** POST /v1/identity/mfa/totp/enable: recovery codes shown once and a session that counts as two-step. */
export interface TotpEnabled {
  recovery_codes: string[]
  session: AuthResult
}

/** The branches a session is narrowed to: null when it reaches every branch (owners, admins, unscoped members). */
export function branchScopeOf(me: Pick<Me, 'branch_ids'> | undefined): ID[] | null {
  return me?.branch_ids ?? null
}

export interface CreateApiKeyInput {
  name: string
  /** Empty or omitted = Sales (NEW-18). Admin must be chosen deliberately; an AI-assistant key can never be Owner. */
  roles?: Role[]
  /** Limit the key to these branches (a branch-scoped member must; B2). */
  branch_ids?: ID[]
}

/** The role a new key gets when none is chosen (NEW-18). */
export const DEFAULT_KEY_ROLE: Role = 'sales'

export type CompanyPatch = Partial<Pick<Company, 'name' | 'legal_name' | 'country' | 'currency' | 'bin_vat_reg_no' | 'address' | 'fiscal_year_start_month' | 'timezone'>>

/** Filters of the activity log; owners and admins only (403 `owner_or_admin_required`; API keys: 403 `user_required`). */
export type AuditListParams = ListParams & {
  /** An actor id as the rows carry it: a member's user id or an API key's id. */
  actor?: string
  /** The action key or its prefix: "books." for one module, "identity.user.invited" for one action. */
  action?: string
}

// A type literal (not an interface) so it is assignable to the client's Query index signature.
export type ListParams = {
  limit?: number
  cursor?: string | null
}

/** Adds the deprecated `token` alias to a session response. */
function session(p: Promise<Omit<AuthResult, 'token'> & { token?: string }>): Promise<AuthResult> {
  return p.then((r) => ({ ...r, token: r.access_token ?? r.token ?? '' }))
}

export const identity = {
  // ── public ──
  login: (c: OwletlyClient, input: LoginInput, opts?: Opts) =>
    session(c.post('/public/v1/identity/auth/login', input, { ...opts, auth: false })),
  signup: (c: OwletlyClient, input: SignupInput, opts?: Opts) =>
    session(c.post('/public/v1/identity/auth/signup', input, { ...opts, auth: false, idempotencyKey: true })),
  /** What the sign-up page may offer: open countries, the terms version, the password rule (beta E3). */
  signupInfo: (c: OwletlyClient, opts?: Opts) => c.get<SignupInfo>('/public/v1/identity/signup', { ...opts, auth: false }),
  /** Leaves an address on the waiting list (a country the beta is not open to); 202 for every address. */
  joinWaitlist: (c: OwletlyClient, input: WaitlistInput, opts?: Opts) =>
    c.post<Accepted>('/public/v1/identity/waitlist', input, { ...opts, auth: false }),

  /** Second sign-in step for an account with two-step login (`login` answered `mfa_required`). */
  loginMfa: (c: OwletlyClient, input: MfaLoginInput, opts?: Opts) =>
    session(c.post('/public/v1/identity/auth/mfa', input, { ...opts, auth: false })),

  // ── email verification and password reset (public; the console's /verify, /forgot and /reset pages) ──
  /** Confirms the address of a sign-up with the emailed link's token. */
  verifyEmail: (c: OwletlyClient, input: VerifyEmailInput, opts?: Opts) =>
    c.post<VerifiedEmail>('/public/v1/identity/auth/verify-email', input, { ...opts, auth: false }),
  /** A fresh verification link for an account that exists and is not confirmed yet; 202 for every address. */
  resendVerification: (c: OwletlyClient, input: EmailInput, opts?: Opts) =>
    c.post<Accepted>('/public/v1/identity/auth/resend-verification', input, { ...opts, auth: false }),
  /** Emails a 30-minute link to choose a new password; 202 for every address. */
  forgotPassword: (c: OwletlyClient, input: EmailInput, opts?: Opts) =>
    c.post<Accepted>('/public/v1/identity/auth/forgot', input, { ...opts, auth: false }),
  /** Sets the new password with the link's token (204); then sign in. */
  resetPassword: (c: OwletlyClient, input: ResetPasswordInput, opts?: Opts) =>
    c.post<void>('/public/v1/identity/auth/reset', input, { ...opts, auth: false }),

  // ── session ──
  me: (c: OwletlyClient, opts?: Opts) => c.get<Me>('/v1/identity/me', opts),
  /** Records that the signed-in owner accepted the terms version in force (GET /me `terms`); 204. */
  acceptTerms: (c: OwletlyClient, input: AcceptTermsInput, opts?: Opts) => c.post<void>('/v1/identity/terms/accept', input, opts),
  /** Replaces the signed-in person's password (and clears a one-time password's change request). */
  changePassword: (c: OwletlyClient, input: ChangePasswordInput, opts?: Opts) =>
    c.post<void>('/v1/identity/auth/change-password', input, opts),

  // ── two-step login (TOTP + recovery codes) ──
  mfaStatus: (c: OwletlyClient, opts?: Opts) => c.get<MfaStatus>('/v1/identity/mfa', opts),
  /** Starts a set-up (the current password again); the secret is shown once. */
  totpSetup: (c: OwletlyClient, input: { password: string }, opts?: Opts) => c.post<TotpSetup>('/v1/identity/mfa/totp/setup', input, opts),
  /** Confirms the set-up with a code from the app: returns the recovery codes (once) and a two-step session. */
  totpEnable: (c: OwletlyClient, input: { code: string }, opts?: Opts) =>
    c.post<TotpEnabled>('/v1/identity/mfa/totp/enable', input, opts).then((r) => ({
      ...r,
      session: { ...r.session, token: r.session.access_token ?? r.session.token ?? '' },
    })),
  /** Turns two-step login off (password and a code or a recovery code). Operators cannot while it is required. */
  totpDisable: (c: OwletlyClient, input: { password: string; code?: string; recovery_code?: string }, opts?: Opts) =>
    c.post<void>('/v1/identity/mfa/totp/disable', input, opts),
  /** New recovery codes (a current TOTP code); the old ones stop working. Shown once. */
  regenerateRecoveryCodes: (c: OwletlyClient, input: { code: string }, opts?: Opts) =>
    c.post<{ recovery_codes: string[] }>('/v1/identity/mfa/recovery-codes', input, opts),
  /** Re-issues the token for another workspace (by id, or pass `{tenant_slug}`). */
  switchTenant: (c: OwletlyClient, tenant: ID | SwitchTenantInput, opts?: Opts) =>
    session(c.post('/v1/identity/auth/switch-tenant', typeof tenant === 'string' ? { tenant_id: tenant } : tenant, opts)),
  /**
   * Ends the session. Tokens are stateless JWTs that expire on their own (session_ttl_hours), so the
   * server only acknowledges (204); always clear the local session too.
   */
  logout: (c: OwletlyClient, opts?: Opts) => c.post<void>('/v1/identity/auth/logout', undefined, opts),

  // ── users (workspace members) ──
  listUsers: (c: OwletlyClient, params?: ListParams, opts?: Opts) => c.page<Member>('/v1/identity/users', params, opts),
  inviteUser: (c: OwletlyClient, input: InviteUserInput, opts?: Opts) => c.post<InviteResult>('/v1/identity/users', input, { idempotencyKey: true, ...opts }),
  updateUser: (c: OwletlyClient, userId: ID, input: UpdateUserInput, opts?: Opts) =>
    c.patch<Member>(`/v1/identity/users/${encodeURIComponent(userId)}`, input, opts),

  // ── roles ──
  listRoles: (c: OwletlyClient, opts?: Opts) => c.get<List<RoleInfo>>('/v1/identity/roles', opts),

  // ── API keys ──
  listApiKeys: (c: OwletlyClient, opts?: Opts) => c.get<Page<ApiKey>>('/v1/identity/api-keys', opts),
  createApiKey: (c: OwletlyClient, input: CreateApiKeyInput, opts?: Opts) =>
    c.post<CreatedApiKey>('/v1/identity/api-keys', input, { idempotencyKey: true, ...opts }),
  /** Revokes a key, or disconnects an AI assistant (kind "oauth"): its tokens stop working at once. */
  revokeApiKey: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<void>(`/v1/identity/api-keys/${encodeURIComponent(id)}`, opts),

  // ── AI-assistant sign-in: the consent screen (/oauth/consent?request=<id> in the console) ──
  getConsentRequest: (c: OwletlyClient, requestId: string, opts?: Opts) =>
    c.get<ConsentRequest>(`/v1/identity/oauth/requests/${encodeURIComponent(requestId)}`, opts),
  /** Approve or deny; then `window.location.assign(result.redirect_to)`. Answered once (409 / 404 after). */
  decideConsent: (c: OwletlyClient, requestId: string, input: ConsentDecision, opts?: Opts) =>
    c.post<ConsentResult>(`/v1/identity/oauth/requests/${encodeURIComponent(requestId)}`, input, opts),

  // ── company (the workspace's legal entity) ──
  getCompany: (c: OwletlyClient, opts?: Opts) => c.get<Company>('/v1/identity/company', opts),
  updateCompany: (c: OwletlyClient, input: CompanyPatch, opts?: Opts) => c.patch<Company>('/v1/identity/company', input, opts),

  // ── the workspace's activity log (Settings → Activity; owners and admins) ──
  /** What was done in this workspace, newest first; `actor` and `action` narrow it, `cursor` pages it. */
  listAudit: (c: OwletlyClient, params?: AuditListParams, opts?: Opts) => c.page<AuditEvent>('/v1/identity/audit', params, opts),
}

export type IdentityApi = typeof identity

/** Query keys, so invalidation stays consistent across apps. */
export const identityKeys = {
  all: ['identity'] as const,
  me: () => ['identity', 'me'] as const,
  mfa: () => ['identity', 'mfa'] as const,
  signupInfo: () => ['identity', 'signup-info'] as const,
  users: (params?: ListParams) => ['identity', 'users', params ?? {}] as const,
  roles: () => ['identity', 'roles'] as const,
  apiKeys: () => ['identity', 'api-keys'] as const,
  consent: (requestId: string) => ['identity', 'oauth-consent', requestId] as const,
  company: () => ['identity', 'company'] as const,
  audit: (params?: AuditListParams) => ['identity', 'audit', params ?? {}] as const,
}
