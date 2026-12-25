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

type Opts = Omit<RequestOptions, 'body' | 'query'>

/** A signed-in user (login / signup / switch-tenant `user`, GET /me `user`). */
export interface User {
  id: ID
  email: string
  name: string
  is_platform_admin: boolean
  created_at: Timestamp
  last_login_at: Timestamp | null
  /** Two-step login (TOTP) is on for this account (added 2026-12-07). */
  two_step_enabled?: boolean
  /** The account signed in with a one-time password: ask for a new one (identity.changePassword; added 2026-12-07). */
  password_change_required?: boolean
  /**
   * The address is confirmed. False only after a self sign-up until the emailed link is opened (identity.verifyEmail):
   * an owner gets no console session until then (403 `email_unverified` at sign-in). Added 2026-12-23 (beta E1).
   */
  email_verified?: boolean
}

/** A workspace member (GET /v1/identity/users, PATCH /v1/identity/users/{id}). */
export interface Member {
  /** Same value as `user_id` (added 2026-12-01 so members look like every other resource). */
  id: ID
  user_id: ID
  email: string
  name: string
  roles: Role[]
  created_at: Timestamp
  last_login_at: Timestamp | null
  /** Set when the member is disabled in this workspace. */
  disabled_at: Timestamp | null
  /**
   * The branches this member is narrowed to; null = every branch (owners and admins always). Public beta, B2: a
   * cashier or branch manager sees and writes only these branches (403 `branch_forbidden` elsewhere).
   */
  branch_ids: ID[] | null
}

/** A workspace the user belongs to (for the tenant switcher). */
export interface TenantMembership {
  id: ID
  slug: string
  name: string
  roles: Role[]
}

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

/** A country pack as the console needs it (GET /me `tenant.pack`, added 2026-12-01). */
export interface CountryPackSummary {
  /** `BD` | `INTL` */
  code: string
  name: string
  version: string
  /** Checkout methods the market offers, default first: BD `cod`, `bkash`; elsewhere `card`. */
  checkout_methods: string[]
  default_checkout_method: string
  /** Payment providers merchants may enable (owletly payments), default first: BD `bkash`; elsewhere `stripe`. */
  checkout_payment_providers: string[]
  default_checkout_provider: string
  cash_on_delivery: boolean
  /** Shoppers can pay by card (never in Bangladesh at launch, ADR-0021 §7). */
  cards_at_checkout: boolean
  /** How the workspace pays Owletly (Flow A): `bkash` (invoice + pay link) | `stripe` (Stripe Billing). */
  billing_rail: string
  billing_currency: string
  /**
   * The checkout address: `bd_district` (Bangladesh: one of the 64 districts, a Bangladeshi mobile) or `international`
   * (country, two lines, city, state / region, postcode, optional phone). Added 2026-12-18 (BUG-0490); older servers omit it.
   */
  address_model?: 'bd_district' | 'international'
  /**
   * How delivery is charged: `bd_zones` (inside / outside Dhaka, set by the Owletly team) or `merchant_shipping` (the
   * merchant's flat rate, free-over threshold and pickup: `GET/PUT /v1/sales/settings/shipping`). Added 2026-12-18.
   */
  delivery_model?: 'bd_zones' | 'merchant_shipping'
}

/** A module as the console sees it: enabled for this workspace (and not killed). */
export interface MeModule {
  id: string
  product: string
  name: string
  color: string
  tier: string
  enabled: boolean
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

/**
 * POST /public/v1/identity/auth/mfa: the challenge token and ONE of a TOTP code or a recovery code.
 *
 * Errors: 401 `invalid_code`, 401 `mfa_challenge_expired` (sign in again), 429 `rate_limited`, and 429
 * `two_step_locked` (2026-12-08): 10 wrong codes within a week pause two-step sign-in for the account (15 minutes,
 * doubling per further wrong code, at most a day; `Retry-After` says how long). The login step answers the same 429
 * while the account is locked. The account holder is emailed.
 */
export interface MfaLoginInput {
  mfa_token: string
  code?: string
  recovery_code?: string
}

/** GET /v1/identity/mfa. */
export interface MfaStatus {
  two_step_enabled: boolean
  enabled_at: Timestamp | null
  setup_pending: boolean
  recovery_codes_left: number
  /** The current session passed two-step login. */
  session_mfa: boolean
  /**
   * Two-step login cannot be switched off by this person: a platform operator while it is required for operators, or
   * (since 2026-12-23, beta E4) the owner of a workspace whose `owner_two_step` policy is required.
   */
  required: boolean
}

/** A country sign-up is open to (GET /public/v1/identity/signup). */
export interface CountryOption {
  code: string
  name: string
}

/**
 * GET /public/v1/identity/signup: what the sign-up page may offer (beta E3, D-1691). Nothing in it is about an account.
 */
export interface SignupInfo {
  /** POST /auth/signup creates workspaces (identity setting allow_self_signup). */
  open: boolean
  /** The console access list is on (A-14): a sign-up joins the waiting list instead (202, `signupWaitlisted`). */
  invite_only: boolean
  /** Countries sign-up is open to; any other country leaves an address with `identity.joinWaitlist`. */
  countries: CountryOption[]
  /** The terms version a sign-up must accept (`SignupInput.accepted_terms_version`); empty = nothing to accept yet. */
  terms_version: string
  password_min_length: number
}

/**
 * POST /public/v1/identity/waitlist: the address (and what the person had typed) of someone the beta is not open to.
 * Always 202 `{accepted: true}`; 3 an hour per address and per connection (429); a malformed address answers 400.
 */
export interface WaitlistInput {
  email: string
  country?: string
  tenant_name?: string
  name?: string
}

/** POST /v1/identity/terms/accept: the version in force (GET /me `terms.current_version`). */
export interface AcceptTermsInput {
  version: string
}

/** GET /me `terms` (beta E3): the terms version in force and the one accepted for this workspace. */
export interface TermsView {
  current_version: string
  accepted_version: string
  accepted_at: Timestamp | null
  /** The person owns this workspace and has not accepted the version in force: show the banner until `identity.acceptTerms`. */
  acceptance_required: boolean
}

/** GET /me `owner_two_step` (beta E4, owners only): the workspace's policy and where the person stands under it. */
export interface OwnerTwoStepView {
  policy: 'optional' | 'required'
  /** The policy is required and this person's two-step login is off. */
  required: boolean
  /** When the 7-day grace ends (required only). */
  grace_until?: Timestamp
  /**
   * The grace ended: this session's roles are withheld until two-step login is set up (`identity.totpSetup` /
   * `totpEnable` still work and answer a two-step session).
   */
  enforced: boolean
  /** This session passed two-step login. */
  session_mfa: boolean
}

/** POST /v1/identity/mfa/totp/setup: shown once. */
export interface TotpSetup {
  secret: string
  /** otpauth:// URI for a QR code (issuer "Owletly"). */
  otpauth_url: string
  issuer: string
  account: string
}

/** POST /v1/identity/mfa/totp/enable: recovery codes shown once and a session that counts as two-step. */
export interface TotpEnabled {
  recovery_codes: string[]
  session: AuthResult
}

export interface ChangePasswordInput {
  current_password: string
  new_password: string
}

// ── email verification and password reset by emailed link (public, no token; beta E1 and E2, 2026-12-23) ─────────

/**
 * POST /public/v1/identity/auth/forgot and /auth/resend-verification. Both answer 202 `{accepted: true}` for EVERY
 * address (nothing says whether it has an account); each allows 3 requests an hour per address and per client
 * (429 `rate_limited` with `Retry-After`); a malformed address answers 400.
 */
export interface EmailInput {
  email: string
}

export interface Accepted {
  accepted: true
}

/** POST /public/v1/identity/auth/verify-email: the token of the link (`/verify?token=…`). 401 `invalid_token` once used, after 24 hours, or when a newer link replaced it. */
export interface VerifyEmailInput {
  token: string
}

export interface VerifiedEmail {
  verified: true
  /** The address that was confirmed (prefill the sign-in). */
  email: string
}

/**
 * POST /public/v1/identity/auth/reset: the token of the link (`/reset?token=…`, 30 minutes, once) and the new password
 * (the workspace's minimum length applies: 400 with a `password` field error). 204: every other sign-in of the account
 * ended, a one-time password's change request is cleared, the address counts as confirmed. 401 `invalid_token` otherwise.
 */
export interface ResetPasswordInput {
  token: string
  password: string
}

export interface Me {
  /** The signed-in user. The server sends null only for API-key credentials (never a console session). */
  user: User
  /** Set when the credential is an API key. */
  api_key: ApiKey | null
  tenant: Tenant | null
  tenants: TenantMembership[]
  /** The suspended workspaces this person owns (as in `AuthResult`; added 2026-12-12, BUG-0438). */
  suspended_workspaces?: TenantMembership[]
  roles: Role[]
  permissions: string[]
  platform_admin: boolean
  /** Every registered module with its enablement for this workspace (empty without a workspace). */
  modules: MeModule[]
  /** This session passed two-step login (added 2026-12-07). */
  session_mfa?: boolean
  /**
   * The account is a platform operator but this session has no two-step login while it is required: platform_admin
   * is false until the person sets it up (identity.totpSetup / totpEnable) and signs in again (A-13).
   */
  operator_mfa_required?: boolean
  /** The terms version in force and the one accepted here; absent for API keys and without a workspace (beta E3). */
  terms?: TermsView
  /** The owner two-step policy of this workspace; absent for anyone who does not own it (beta E4). */
  owner_two_step?: OwnerTwoStepView
  /**
   * The branches this session reaches; null (or absent) = every branch. Public beta, B2: the shell's branch switcher
   * offers these, and the branch-aware pages narrow to them.
   */
  branch_ids?: ID[] | null
}

/** The branches a session is narrowed to: null when it reaches every branch (owners, admins, unscoped members). */
export function branchScopeOf(me: Pick<Me, 'branch_ids'> | undefined): ID[] | null {
  return me?.branch_ids ?? null
}

export interface LoginInput {
  email: string
  password: string
  /** Pick a workspace at sign-in (otherwise the server uses the first usable membership). */
  tenant_slug?: string
}

/**
 * POST /public/v1/identity/auth/signup (403 `signup_disabled` unless identity's allow_self_signup is on; 403
 * `signup_country_closed` with `countries` for a country the beta is not open to; 202 `waitlisted` while invite-only;
 * 409 `slug_taken`; 400 with field errors, `accepted_terms_version` `required` or `terms_version_outdated` with
 * `current_terms_version` when the terms changed under the page). An address that has an account already is answered
 * like a new sign-up (201, `email_verification_required`, no token) and the holder is emailed instead: the endpoint
 * never says whether an address has an account.
 */
export interface SignupInput {
  /** The business / workspace name. */
  tenant_name: string
  /** Workspace slug (lowercase, URL-safe). */
  slug: string
  email: string
  password: string
  /** The owner's display name. */
  name: string
  /**
   * The workspace's country, ISO 3166-1 alpha-2 (optional, default BD). It selects the country pack (ADR-0019): the
   * workspace's currency, time zone, locale and payment rails (ADR-0021). Anything else answers 400 with a `country`
   * field error `invalid_country`. Sign-up is open to `SignupInfo.countries` only (D-1691).
   */
  country?: string
  /**
   * The terms version the owner ticked (`SignupInfo.terms_version`, shown next to the checkbox). Required, and equal to
   * the version in force, while one is set; stored on the membership and audited. Added 2026-12-23 (beta E3).
   */
  accepted_terms_version?: string
}

export interface SwitchTenantInput {
  tenant_id?: ID
  tenant_slug?: string
}

export interface InviteUserInput {
  email: string
  name: string
  roles: Role[]
  /** Optional; a temporary password is generated (and returned once) otherwise. */
  password?: string
  /** Narrow the member to these branches (none = every branch; refused for owners and admins; B2). */
  branch_ids?: ID[]
}

export interface InviteResult {
  member: Member
  /** false when the e-mail already had an account and was only added to this workspace. */
  created: boolean
  /** Returned ONCE when the account was created without a password (no e-mail delivery yet). */
  temporary_password?: string
}

export interface UpdateUserInput {
  roles?: Role[]
  disabled?: boolean
  /** Replace the member's branches: omit = unchanged, [] = every branch (B2). */
  branch_ids?: ID[]
}

export interface ApiKey {
  id: ID
  name: string
  /** Display prefix, e.g. "owletly_sk_3fZk9Q" — the secret is never returned again ("owletly_oauth" for a connected assistant). */
  prefix: string
  roles: Role[]
  created_by: ID | null
  /** The branches the key is limited to; null = every branch its creator reaches (B2). */
  branch_ids?: ID[] | null
  created_at: Timestamp
  last_used_at: Timestamp | null
  revoked_at: Timestamp | null
  /**
   * "api_key": a secret was shown once. "oauth": an AI assistant connected through the consent screen (no secret
   * exists; revoking it disconnects the assistant). 2026-12-07. "agent": the autopilot's agent principal
   * ("pilot@<workspace>", no secret, no role, exactly `agent_permissions`; revoking it stops the autopilot; ADR-0030).
   */
  kind?: 'api_key' | 'oauth' | 'agent'
  /** The agent of a kind "agent" row ("pilot"). */
  agent?: string
  /** Exactly what a kind "agent" row holds: the permissions of the autopilot's enabled actions. */
  agent_permissions?: string[]
  agent_updated_at?: Timestamp
  oauth_client_id?: string
  oauth_client_name?: string
  /**
   * NEW-18: a key to re-issue — it holds every scope at once ("all_scopes", the dev-era default) or gives an AI
   * assistant the owner role ("assistant_owner"). Show a warning and offer to revoke it.
   */
  full_access?: boolean
  full_access_reason?: 'all_scopes' | 'assistant_owner'
}

export interface CreatedApiKey {
  api_key: ApiKey
  /** owletly_sk_… — shown once. */
  secret: string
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

// ── AI-assistant sign-in (OAuth 2.1 for the MCP server; the console renders the consent screen) ─────────────────

/** One scope on the consent screen. */
export interface ConsentScope {
  scope: 'mcp:read' | 'mcp:write'
  title: string
  description: string
  /** The assistant asked for it (pre-tick it). */
  requested: boolean
}

/**
 * GET /v1/identity/oauth/requests/{id}: what the consent screen at `/oauth/consent?request=<id>` shows. Show the
 * client's name, `redirect_host` plainly, a warning when `local_redirect`, every note, the scopes (untick writing to
 * connect a look-only assistant) and the role (default `default_role`; never Owner). 404 `oauth_request_expired`
 * after 10 minutes or once answered; 403 for a person without `identity.api_key.manage` or an API key.
 */
export interface ConsentRequest {
  id: string
  client: {
    client_id: string
    name: string
    uri?: string
    logo_uri?: string
    /** "dynamic" (self-registered: Owletly cannot verify it) or "metadata_document" (identified by `domain`). */
    kind: 'dynamic' | 'metadata_document'
    domain?: string
  }
  redirect_host: string
  local_redirect: boolean
  scopes: ConsentScope[]
  /** The workspace the assistant will act in (the session's; switch workspace first to connect another). */
  workspace: { id: ID; slug: string; name: string; roles: Role[] }
  default_role: Role
  roles: { role: Role; description: string }[]
  /** The MCP server the tokens are for. */
  resource: string
  expires_at: Timestamp
  notes: string[]
}

export interface ConsentDecision {
  approve: boolean
  /** A subset of the requested scopes (omit = all requested). */
  scopes?: ('mcp:read' | 'mcp:write')[]
  /** Omit = `default_role` (Sales to act, Viewer to look). 422 assistant_key_owner_refused for owner. */
  role?: Role
}

/** Send the browser to `redirect_to` (back to the assistant, with a one-time code or access_denied). */
export interface ConsentResult {
  redirect_to: string
  grant?: ApiKey
}

/** contracts.Address. */
export interface CompanyAddress {
  line1: string
  area?: string
  upazila?: string
  district?: string
  division?: string
  post_code?: string
  /** ISO 3166-1 alpha-2, default BD. */
  country?: string
}

/** The legal entity of the workspace (GET/PATCH /v1/identity/company). */
export interface Company {
  /** null until the company is saved the first time. */
  id: ID | null
  tenant_id: ID
  name: string
  legal_name: string
  country: string
  currency: string
  bin_vat_reg_no: string
  address: CompanyAddress
  fiscal_year_start_month: number
  timezone: string
  created_at: Timestamp | null
  updated_at: Timestamp | null
}

export type CompanyPatch = Partial<Pick<Company, 'name' | 'legal_name' | 'country' | 'currency' | 'bin_vat_reg_no' | 'address' | 'fiscal_year_start_month' | 'timezone'>>

export interface RoleInfo {
  role: Role
  description: string
  permissions: string[]
}

/**
 * One row of the workspace's activity log (GET /v1/identity/audit; beta E17, 2026-12-23): who did what to which
 * resource, and when. Never the payloads, the client address or the request id (those stay with Owletly's operators).
 */
export interface AuditEvent {
  id: ID
  at: Timestamp
  actor: AuditActor
  /** The action key, "<module>.<entity>.<verb>", e.g. "identity.user.invited". */
  action: string
  /** "<module>.<entity>", e.g. "identity.api_key"; may be empty. */
  resource: string
  resource_id: string
}

/** Who acted: a member (`user`, id = user id), a key or connected assistant (`api_key`, id = key id), a job (`system`) or Owletly support (`platform_admin`, no id). */
export interface AuditActor {
  type: 'user' | 'api_key' | 'agent' | 'system' | 'platform_admin' // agent: the autopilot's principal (ADR-0030)
  id: string
  name: string
}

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
