/**
 * identity — tenants, users, roles, API keys, companies (contract §1, §10).
 *
 * TODO(identity): services/core/internal/modules/identity does not exist yet. Paths and shapes below
 * follow the contract: public endpoints at /public/v1/identity/* (no auth), the rest at /v1/identity/*
 * (tenant from the credential, never from the URL). Reconcile once the module lands; keep function
 * names stable — apps call these, not raw paths.
 */
import type { RequestOptions, SolaClient } from '../client'
import type { ID, List, Role, Timestamp } from '../types'

type Opts = Omit<RequestOptions, 'body' | 'query'>

export interface User {
  id: ID
  email: string
  name: string
  phone?: string | null
  status: 'active' | 'invited' | 'disabled'
  roles: Role[]
  platform_admin?: boolean
  last_login_at?: Timestamp | null
  created_at: Timestamp
}

/** A workspace the user belongs to (for the tenant switcher). */
export interface TenantMembership {
  id: ID
  slug: string
  name: string
  roles: Role[]
  status?: 'active' | 'suspended' | (string & {})
}

export interface Tenant {
  id: ID
  slug: string
  name: string
  status: string
  country: string
  currency: string
  timezone: string
  locale: string
  plan: string
  metadata?: Record<string, unknown>
  created_at: Timestamp
  updated_at: Timestamp
}

/** Returned by login, signup and switch-tenant. Store `token` with AuthStore.setToken. */
export interface AuthResult {
  token: string
  expires_at: Timestamp
  user: User
  /** The tenant the token is scoped to (null for platform-only admins). */
  tenant: TenantMembership | null
  tenants: TenantMembership[]
}

export interface Me {
  user: User
  tenant: Tenant | null
  tenants: TenantMembership[]
  roles: Role[]
  permissions: string[]
  platform_admin: boolean
}

export interface LoginInput {
  email: string
  password: string
  /** Pick a workspace at sign-in (otherwise the server uses the last one). */
  tenant_slug?: string
}

export interface SignupInput {
  email: string
  password: string
  name: string
  business_name: string
  phone?: string
  /** ISO country; BD by default. */
  country?: string
}

export interface InviteUserInput {
  email: string
  name: string
  roles: Role[]
}

export interface UpdateUserInput {
  name?: string
  roles?: Role[]
  status?: 'active' | 'disabled'
}

export interface ApiKey {
  id: ID
  name: string
  /** Display prefix, e.g. "sola_sk_3fZk9Q" — the secret is never returned again. */
  prefix: string
  roles: Role[]
  created_at: Timestamp
  last_used_at: Timestamp | null
  expires_at: Timestamp | null
  revoked_at: Timestamp | null
}

export interface CreatedApiKey extends ApiKey {
  /** sola_sk_… — shown once. */
  secret: string
}

export interface CreateApiKeyInput {
  name: string
  roles: Role[]
  expires_at?: Timestamp | null
}

export interface Company {
  id: ID
  name: string
  legal_name?: string | null
  country: string
  currency: string
  vat_registration_no?: string | null
  trade_license_no?: string | null
  address?: string | null
  is_default?: boolean
  created_at: Timestamp
}

export interface CompanyInput {
  name: string
  legal_name?: string
  country?: string
  currency?: string
  vat_registration_no?: string
  trade_license_no?: string
  address?: string
}

export interface RoleInfo {
  name: Role
  description: string
  permissions: string[]
}

// A type literal (not an interface) so it is assignable to the client's Query index signature.
export type ListParams = {
  limit?: number
  cursor?: string | null
  q?: string
}

export const identity = {
  // ── public ──
  login: (c: SolaClient, input: LoginInput, opts?: Opts) => c.post<AuthResult>('/public/v1/identity/login', input, { ...opts, auth: false }),
  signup: (c: SolaClient, input: SignupInput, opts?: Opts) =>
    c.post<AuthResult>('/public/v1/identity/signup', input, { ...opts, auth: false, idempotencyKey: true }),

  // ── session ──
  me: (c: SolaClient, opts?: Opts) => c.get<Me>('/v1/identity/me', opts),
  switchTenant: (c: SolaClient, tenantId: ID, opts?: Opts) => c.post<AuthResult>('/v1/identity/switch-tenant', { tenant_id: tenantId }, opts),
  /** Best effort: revokes the token server-side. Always clear the local session too. */
  logout: (c: SolaClient, opts?: Opts) => c.post<void>('/v1/identity/logout', undefined, opts),

  // ── users ──
  listUsers: (c: SolaClient, params?: ListParams, opts?: Opts) => c.page<User>('/v1/identity/users', params, opts),
  getUser: (c: SolaClient, id: ID, opts?: Opts) => c.get<User>(`/v1/identity/users/${encodeURIComponent(id)}`, opts),
  inviteUser: (c: SolaClient, input: InviteUserInput, opts?: Opts) => c.post<User>('/v1/identity/users', input, { idempotencyKey: true, ...opts }),
  updateUser: (c: SolaClient, id: ID, input: UpdateUserInput, opts?: Opts) => c.patch<User>(`/v1/identity/users/${encodeURIComponent(id)}`, input, opts),

  // ── roles ──
  listRoles: (c: SolaClient, opts?: Opts) => c.get<List<RoleInfo>>('/v1/identity/roles', opts),

  // ── API keys ──
  listApiKeys: (c: SolaClient, params?: ListParams, opts?: Opts) => c.page<ApiKey>('/v1/identity/api-keys', params, opts),
  createApiKey: (c: SolaClient, input: CreateApiKeyInput, opts?: Opts) =>
    c.post<CreatedApiKey>('/v1/identity/api-keys', input, { idempotencyKey: true, ...opts }),
  revokeApiKey: (c: SolaClient, id: ID, opts?: Opts) => c.delete<void>(`/v1/identity/api-keys/${encodeURIComponent(id)}`, opts),

  // ── companies (legal entities inside a tenant) ──
  listCompanies: (c: SolaClient, params?: ListParams, opts?: Opts) => c.page<Company>('/v1/identity/companies', params, opts),
  createCompany: (c: SolaClient, input: CompanyInput, opts?: Opts) => c.post<Company>('/v1/identity/companies', input, { idempotencyKey: true, ...opts }),
  updateCompany: (c: SolaClient, id: ID, input: Partial<CompanyInput>, opts?: Opts) =>
    c.patch<Company>(`/v1/identity/companies/${encodeURIComponent(id)}`, input, opts),
}

export type IdentityApi = typeof identity

/** Query keys, so invalidation stays consistent across apps. */
export const identityKeys = {
  all: ['identity'] as const,
  me: () => ['identity', 'me'] as const,
  users: (params?: ListParams) => ['identity', 'users', params ?? {}] as const,
  roles: () => ['identity', 'roles'] as const,
  apiKeys: () => ['identity', 'api-keys'] as const,
  companies: () => ['identity', 'companies'] as const,
}
