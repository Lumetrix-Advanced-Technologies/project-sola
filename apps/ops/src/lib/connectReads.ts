/**
 * owletly connect's ops read APIs (connect.md §7.1, run 4, 2026-12-05): typed, defensive views of what ops relays from
 * contracts.ConnectOps, contracts.MetaPrivacy, contracts.MetaChannels and contracts.APIKeyDirectory. They replace the
 * audit-log reconstructions of D-869 (app credentials, Meta state, API keys, data deletion requests) and the job-based
 * views of a connection (its runs, webhook inbox and dead letters).
 *
 * Global reads (ops.integration.read, not audited):
 *   GET /ops/v1/connect/platforms · /connect/app-credentials · /connect/meta/data-deletions · /connect/privacy-reviews
 *   GET /ops/v1/connect/connections (every workspace's connections, disconnected ones too: ids and states, no names)
 * One workspace's data (ops.tenant.read, audited as ops.tenant_data.viewed with the operator's access reason):
 *   GET /ops/v1/tenants/{tid}/connect/connections[/{cid}[/runs|/webhooks|/dead-letters|/order-links]] · /connect/meta
 *   · /api-keys
 *
 * The access reason travels as `?reason=` like every other audited ops read (the SDK's pattern): an X-Ops-Reason header
 * cannot carry the free text operators type (fetch refuses header values outside ISO-8859-1, e.g. Bangla or ’).
 * Nothing here holds a secret or token (masked hints only), a buyer's contact or the person behind a Meta login.
 *
 * The defensive JSON readers are in connectJson.ts, the connections in connectConnections.ts and a connection's runs,
 * webhook inbox, dead letters and order imports in connectRuns.ts.
 */
import type { OwletlyClient } from '@owletly/sdk'
import { ops, type FlagState } from '@owletly/sdk/modules/ops'
import { PLATFORMS, isPlatform, parsePlatformFlag, platformLook, platformOfFlag } from './connect'
import {
  type Obj,
  bool,
  dataOf,
  isObj,
  num,
  objArr,
  optBool,
  optStr,
  str,
  strArr,
} from './connectJson'
import {
  type OrderLinkFilter,
  parseDeadLetters,
  parseInbox,
  parseOrderLinks,
  parseSyncRuns,
} from './connectRuns'
import {
  type OpsConnection,
  parseConnection,
  parseConnectionDetail,
  parseConnections,
  parseGlobalConnections,
} from './connectConnections'

// ───────────────────────────── platforms ─────────────────────────────

export interface FlagView {
  key: string
  default: boolean
  /** The global override (null = none: the default applies). */
  global: boolean | null
  effective: boolean
}

/** One platform profile as GET /ops/v1/connect/platforms answers it. */
interface OpsPlatform {
  platform: string
  name: string
  /** store | marketplace | catalog | sourcing */
  kind: string
  auth: string
  capabilities: string[]
  /** The adapter's pinned API version. */
  api_version: string
  /** The operator's override (connect.set_app_extras api_version), null = the pinned one is used. */
  api_version_override: string | null
  docs: string | null
  live_gate: string | null
  rate_limit: string | null
  scopes: string[]
  regions: string[]
  mode: string
  /** A live adapter is registered in this owletly-core build. */
  live_adapter: boolean
  /** owletly's app at the platform is set (the server environment holds it, D-1676). */
  app_configured: boolean
  collects_payment: boolean
  channel_fulfils: boolean
  api_key_paste: boolean
  flag: FlagView
  /** Live (not disconnected) connections across workspaces, and those in error. */
  connections: number
  errors: number
}

function flagView(o: unknown, platform: string): FlagView {
  const f = isObj(o) ? o : {}
  return { key: str(f.key, `connect.${platform}.enabled`), default: bool(f.default), global: optBool(f.global), effective: bool(f.effective) }
}

export function parsePlatforms(raw: unknown): OpsPlatform[] {
  return dataOf(raw)
    .map((o) => {
      const platform = str(o.platform)
      return {
        platform,
        name: str(o.name, platformLook(platform).short),
        kind: str(o.kind),
        auth: str(o.auth),
        capabilities: strArr(o.capabilities),
        api_version: str(o.api_version),
        api_version_override: optStr(o.api_version_override),
        docs: optStr(o.docs),
        live_gate: optStr(o.live_gate),
        rate_limit: optStr(o.rate_limit),
        scopes: strArr(o.scopes),
        regions: strArr(o.regions),
        mode: str(o.mode),
        live_adapter: bool(o.live_adapter),
        app_configured: bool(o.app_configured),
        collects_payment: bool(o.collects_payment),
        channel_fulfils: bool(o.channel_fulfils),
        api_key_paste: bool(o.api_key_paste),
        flag: flagView(o.flag, platform),
        connections: num(o.connections),
        errors: num(o.errors),
      }
    })
    .filter((p) => p.platform !== '')
}

export const KIND_LABEL: Record<string, string> = { store: 'Online store', marketplace: 'Marketplace', catalog: 'Catalog', sourcing: 'Sourcing', digital: 'Digital products' }

/** What a platform card shows, from the profiles when they could be read, else from the manifest's flags alone. */
export interface PlatformInfo {
  platform: string
  name: string
  kind: string | null
  gate: string | null
  apiVersion: string | null
  apiVersionOverride: string | null
  docs: string | null
  rateLimit: string | null
  /** null = unknown (the profiles could not be read). */
  liveAdapter: boolean | null
  appConfigured: boolean | null
  flag: FlagView | null
  fromProfiles: boolean
}

/**
 * The platforms in the console's gallery order (then any the server adds). With the profiles the name, gate, API version
 * and flag come from connect itself; without them (read refused or failing) the flag descriptions still give a name and a
 * gate (D-871), so the switches keep working.
 */
export function platformInfos(profiles: readonly OpsPlatform[] | null, flags: readonly FlagState[], liveAdapters: readonly string[]): PlatformInfo[] {
  const byFlag = new Map(flags.filter((f) => platformOfFlag(f.key)).map((f) => [platformOfFlag(f.key) as string, f]))
  const byProfile = new Map((profiles ?? []).map((p) => [p.platform, p]))
  const keys = [...PLATFORMS, ...[...byProfile.keys(), ...byFlag.keys()].filter((p) => !isPlatform(p))]
  const out: PlatformInfo[] = []
  for (const p of [...new Set(keys)]) {
    const pr = byProfile.get(p)
    const f = byFlag.get(p)
    if (pr) {
      out.push({
        platform: p,
        name: pr.name,
        kind: pr.kind || null,
        gate: pr.live_gate,
        apiVersion: pr.api_version || null,
        apiVersionOverride: pr.api_version_override,
        docs: pr.docs,
        rateLimit: pr.rate_limit,
        liveAdapter: pr.live_adapter,
        appConfigured: pr.app_configured,
        flag: pr.flag,
        fromProfiles: true,
      })
      continue
    }
    if (profiles && profiles.length && !f) continue // the server no longer knows it
    const parsed = f ? parsePlatformFlag(f.description) : { name: null, gate: null }
    out.push({
      platform: p,
      name: parsed.name ?? platformLook(p).short,
      kind: null,
      gate: parsed.gate,
      apiVersion: null,
      apiVersionOverride: null,
      docs: null,
      rateLimit: null,
      liveAdapter: profiles ? null : liveAdapters.includes(p),
      appConfigured: null,
      flag: f ? { key: f.key, default: f.default, global: f.global, effective: f.effective } : null,
      fromProfiles: false,
    })
  }
  return out
}

// ───────────────────────────── app credentials ─────────────────────────────

/**
 * One value of Owletly's app as ops sees it: never the value. A secret comes from the server environment (source
 * platform_env, `env` its OWLETLY_<PLATFORM>_* variable, D-1676); a public extra from connect's row (source db).
 */
export interface SecretView {
  set: boolean
  /** "••••last4" */
  hint: string | null
  /** platform_env | db */
  source: string | null
  env: string | null
}

function secretView(o: unknown): SecretView {
  const s = isObj(o) ? o : {}
  return { set: bool(s.set), hint: optStr(s.hint), source: optStr(s.source), env: optStr(s.env) }
}

/** The server environment's section for owletly's app at a platform (D-1676): variable names only. */
export interface EnvAppView {
  provider: string
  /** Every required variable is set: the environment is the app's source. */
  configured: boolean
  /** Every variable of the section, set or not. */
  variables: string[]
  /** The ones set on this owletly-core. */
  set: string[]
}

/** owletly's app at one platform (GET /ops/v1/connect/app-credentials). */
export interface AppCredentialView {
  platform: string
  name: string
  /** The server environment holds the app. */
  configured: boolean
  client_id: string | null
  /** The operator's API version override (null = the adapter's pinned one). */
  api_version: string | null
  client_secret: SecretView
  webhook_secret: SecretView
  /** Public extras (connect's row) and the environment's (application_id, verify_token), all masked. */
  extras: Record<string, SecretView>
  /** platform_env (the server environment holds the app, D-1676) | none */
  source: string
  /** The environment's section for this platform (null: the platform has none). */
  env: EnvAppView | null
  /** Of the extras row. */
  updated_at: string | null
  updated_by: string | null
  /** The meta_catalog app is owletly's one Meta app. */
  meta_app: boolean
}

interface AppCredentials {
  data: AppCredentialView[]
  byPlatform: Map<string, AppCredentialView>
}

export function parseAppCredentials(raw: unknown): AppCredentials {
  const data = dataOf(raw).map((o) => {
    const extras: Record<string, SecretView> = {}
    if (isObj(o.extras)) for (const [k, v] of Object.entries(o.extras)) extras[k] = secretView(v)
    return {
      platform: str(o.platform),
      name: str(o.name, platformLook(str(o.platform)).short),
      configured: bool(o.configured),
      client_id: optStr(o.client_id),
      api_version: optStr(o.api_version),
      client_secret: secretView(o.client_secret),
      webhook_secret: secretView(o.webhook_secret),
      extras,
      source: str(o.source, 'none'),
      env: isObj(o.env) ? { provider: str(o.env.provider), configured: bool(o.env.configured), variables: strArr(o.env.variables), set: strArr(o.env.set) } : null,
      updated_at: optStr(o.updated_at),
      updated_by: optStr(o.updated_by),
      meta_app: bool(o.meta_app),
    }
  })
  return { data, byPlatform: new Map(data.map((d) => [d.platform, d])) }
}

export type Tone = 'ok' | 'degraded' | 'down' | 'neutral'

/** What an operator should know about one secret of Owletly's app: where it comes from, never its value. */
export function secretState(s: SecretView): { tone: Tone; text: string } {
  if (!s.set) return { tone: 'neutral', text: 'Not set' }
  return { tone: 'ok', text: `From ${s.env ?? 'the server environment'} (deploy/prod/.env).` }
}

/**
 * The state of one platform's app for the card's badge: configured (the environment holds it), half set (owletly-core
 * refuses such a file at start; a variable is missing) or not set.
 */
export function appCredentialTone(a: AppCredentialView): Tone {
  if (a.configured) return 'ok'
  if (a.env && a.env.set.length) return 'degraded'
  return 'neutral'
}

// ───────────────────────────── Meta (closer), one workspace ─────────────────────────────

export interface MetaLoginView {
  id: string
  /** facebook | whatsapp */
  kind: string
  /** Masked by ops ("••••8733"). */
  external_id: string
  /** Only a WhatsApp business has a name here: ops blanks the person behind a Facebook login. */
  business_name: string | null
  token_type: string | null
  token_hint: string | null
  scopes: string[]
  expires_at: string | null
  /** active | reauth_required | disconnected */
  status: string
  last_checked_at: string | null
  last_error: string | null
  created_at: string | null
}

export interface MetaAssetView {
  id: string
  login_id: string | null
  channel_account_id: string | null
  /** messenger | instagram | whatsapp */
  channel: string
  name: string
  info: Record<string, string>
  status: string
  token_hint: string | null
  token_expires_at: string | null
  token_valid: boolean
  token_checked_at: string | null
  subscribed_fields: string[]
  /** unknown | subscribed | partial | failed | unsubscribed */
  subscription_state: string
  /** not_applicable | pending | registered | failed | expired */
  registration_state: string
  register_by: string | null
  last_error: string | null
  reauth_required: boolean
}

interface TenantMetaView {
  mode: string
  enabled: boolean
  app_ready: boolean
  /** platform_env | closer_settings | null */
  app_source: string | null
  graph_version: string | null
  logins: MetaLoginView[]
  assets: MetaAssetView[]
  capi: { enabled: boolean; mode: string; sent_24h: number; failed_24h: number; pending: number }
  catalog_connections: OpsConnection[]
  warnings: string[]
}

export function parseTenantMeta(raw: unknown, tenantId: string): TenantMetaView {
  const o = isObj(raw) ? raw : {}
  const capi = isObj(o.capi) ? o.capi : {}
  return {
    mode: str(o.mode),
    enabled: bool(o.enabled),
    app_ready: bool(o.app_ready),
    app_source: optStr(o.app_source),
    graph_version: optStr(o.graph_version),
    logins: objArr(o.logins).map((l) => {
      const kind = str(l.kind)
      return {
        id: str(l.id),
        kind,
        external_id: str(l.external_id),
        // never a person's name (D-877): only a WhatsApp business carries one
        business_name: kind === 'whatsapp' ? optStr(l.name) : null,
        token_type: optStr(l.token_type),
        token_hint: optStr(l.token_hint),
        scopes: strArr(l.scopes),
        expires_at: optStr(l.expires_at),
        status: str(l.status),
        last_checked_at: optStr(l.last_checked_at),
        last_error: optStr(l.last_error),
        created_at: optStr(l.created_at),
      }
    }),
    assets: objArr(o.assets).map((a) => {
      const info: Record<string, string> = {}
      if (isObj(a.info)) for (const [k, v] of Object.entries(a.info)) if (typeof v === 'string') info[k] = v
      return {
        id: str(a.id),
        login_id: optStr(a.login_id),
        channel_account_id: optStr(a.channel_account_id),
        channel: str(a.channel),
        name: str(a.name),
        info,
        status: str(a.status),
        token_hint: optStr(a.token_hint),
        token_expires_at: optStr(a.token_expires_at),
        token_valid: bool(a.token_valid),
        token_checked_at: optStr(a.token_checked_at),
        subscribed_fields: strArr(a.subscribed_fields),
        subscription_state: str(a.subscription_state, 'unknown'),
        registration_state: str(a.registration_state, 'not_applicable'),
        register_by: optStr(a.register_by),
        last_error: optStr(a.last_error),
        reauth_required: bool(a.reauth_required),
      }
    }),
    capi: { enabled: bool(capi.enabled), mode: str(capi.mode), sent_24h: num(capi.sent_24h), failed_24h: num(capi.failed_24h), pending: num(capi.pending) },
    catalog_connections: objArr(o.catalog_connections).map((c) => parseConnection(c, tenantId)),
    warnings: strArr(o.warnings),
  }
}

/** One asset's problems, in plain words (empty = fine). */
export function metaAssetProblems(a: MetaAssetView, now: number): string[] {
  if (a.status === 'disconnected') return []
  const out: string[] = []
  if (a.reauth_required) out.push('The owner must reconnect it')
  else if (!a.token_valid) out.push('Token invalid')
  if (a.token_expires_at && Date.parse(a.token_expires_at) - now < 7 * 86_400_000) out.push(Date.parse(a.token_expires_at) < now ? 'Token expired' : 'Token expires within 7 days')
  if (a.subscription_state === 'failed' || a.subscription_state === 'partial' || a.subscription_state === 'unsubscribed') out.push(`Webhooks ${a.subscription_state}`)
  if (a.registration_state === 'failed' || a.registration_state === 'expired') out.push(`Number registration ${a.registration_state}`)
  else if (a.registration_state === 'pending') out.push(a.register_by && Date.parse(a.register_by) < now ? 'Number registration overdue' : 'Number registration pending')
  return out
}

export const META_APP_SOURCE_LABEL: Record<string, string> = {
  platform_env: 'Owletly’s Meta app (server environment, OWLETLY_META_*)',
  closer_settings: 'closer’s development settings (the public app id only; no secret: not ready)',
}

// ───────────────────────────── Meta data deletions and privacy reviews ─────────────────────────────

export interface PrivacyReviewRow {
  tenant_id: string
  connection_id: string
  platform: string
  status: string
  reason: string
  ref: string
  at: string | null
  /** P2i (NEW-16, 2026-12-07): the operator decides by then (meta_deletion_review_days after the request). */
  due_at: string | null
  overdue: boolean
  /** When connect disconnected the catalog automatically (null: still connected, the automatic disconnect is off). */
  disconnected_at: string | null
}

function privacyReviewRow(o: Obj): PrivacyReviewRow {
  return {
    tenant_id: str(o.tenant_id),
    connection_id: str(o.connection_id),
    platform: str(o.platform),
    status: str(o.status),
    reason: str(o.reason),
    ref: str(o.ref),
    at: optStr(o.at),
    due_at: optStr(o.due_at),
    overdue: o.overdue === true,
    disconnected_at: optStr(o.disconnected_at),
  }
}

/** Flagged connections, the overdue ones first, then by deadline (none last). */
export function parsePrivacyReviews(raw: unknown): PrivacyReviewRow[] {
  return dataOf(raw)
    .map(privacyReviewRow)
    .filter((r) => r.connection_id !== '')
    .sort((a, b) => Number(b.overdue) - Number(a.overdue) || (a.due_at ?? '\uffff').localeCompare(b.due_at ?? '\uffff'))
}

export interface MetaDeletionView {
  id: string
  confirmation_code: string
  /** data_deletion | deauthorize */
  kind: string
  /** received | completed | failed */
  status: string
  workspace_ids: string[]
  workspaces: number
  logins_erased: number
  assets_disconnected: number
  catalog_flagged: number
  attempts: number
  last_error: string | null
  requested_at: string
  completed_at: string | null
  /** The catalog connections still waiting for a review under this code. */
  catalog_reviews: PrivacyReviewRow[]
}

interface MetaDeletionPage {
  data: MetaDeletionView[]
  /** Pass as `before` for the next page (the server's next_before). */
  next_cursor: string | null
}

export function parseDataDeletions(raw: unknown): MetaDeletionPage {
  const data = dataOf(raw).map((o) => ({
    id: str(o.id),
    confirmation_code: str(o.confirmation_code),
    kind: str(o.kind, 'data_deletion'),
    status: str(o.status),
    workspace_ids: strArr(o.workspace_ids),
    workspaces: num(o.workspaces),
    logins_erased: num(o.logins_erased),
    assets_disconnected: num(o.assets_disconnected),
    catalog_flagged: num(o.catalog_flagged),
    attempts: num(o.attempts),
    last_error: optStr(o.last_error),
    requested_at: str(o.requested_at),
    completed_at: optStr(o.completed_at),
    catalog_reviews: objArr(o.catalog_reviews).map(privacyReviewRow),
  }))
  return { data, next_cursor: isObj(raw) ? optStr(raw.next_before) : null }
}

export const DELETION_STATUS_LOOK: Record<string, { label: string; tone: Tone | 'info' }> = {
  received: { label: 'Erasing', tone: 'info' },
  completed: { label: 'Completed', tone: 'ok' },
  failed: { label: 'Needs attention', tone: 'down' },
}

// ───────────────────────────── API keys ─────────────────────────────

export interface ApiKeyView {
  id: string
  name: string
  prefix: string
  scopes: string[]
  roles: string[]
  created_by: string | null
  created_at: string
  last_used_at: string | null
  /** Always null today: owletly API keys are revoked, never expire. */
  expires_at: string | null
  revoked_at: string | null
}

export function parseApiKeys(raw: unknown): ApiKeyView[] {
  return dataOf(raw)
    .map((o) => ({
      id: str(o.id),
      name: str(o.name),
      prefix: str(o.prefix),
      scopes: strArr(o.scopes),
      roles: strArr(o.roles),
      created_by: optStr(o.created_by),
      created_at: str(o.created_at),
      last_used_at: optStr(o.last_used_at),
      expires_at: optStr(o.expires_at),
      revoked_at: optStr(o.revoked_at),
    }))
    .filter((k) => k.id !== '')
    .sort((a, b) => Number(Boolean(a.revoked_at)) - Number(Boolean(b.revoked_at)) || Date.parse(b.created_at) - Date.parse(a.created_at))
}

// ───────────────────────────── requests ─────────────────────────────

const enc = encodeURIComponent
const tenantBase = (tid: string) => `/ops/v1/tenants/${enc(tid)}`
type Sig = { signal?: AbortSignal }
/** An audited read: the operator's access reason ('' = none given; the server records that too). */
type Reason = { reason?: string }

export interface RunsQuery {
  status?: string | null
  kind?: string | null
  limit?: number
  cursor?: string | null
}

export interface InboxQuery {
  status?: string | null
  topic?: string | null
  limit?: number
  cursor?: string | null
}

const q = (o: Record<string, string | number | boolean | null | undefined>) => {
  const out: Record<string, string | number | boolean> = {}
  for (const [k, v] of Object.entries(o)) if (v !== null && v !== undefined && v !== '') out[k] = v
  return out
}

/** The connect read routes of the ops control plane (connect.md §7.1). Each answer is parsed defensively. */
export const connectReads = {
  platforms: (c: OwletlyClient, o?: Sig) => c.get<unknown>('/ops/v1/connect/platforms', o).then(parsePlatforms),
  appCredentials: (c: OwletlyClient, o?: Sig) => c.get<unknown>('/ops/v1/connect/app-credentials', o).then(parseAppCredentials),
  dataDeletions: (c: OwletlyClient, p: { status?: string | null; code?: string | null; before?: string | null; limit?: number }, o?: Sig) =>
    c.get<unknown>('/ops/v1/connect/meta/data-deletions', { ...o, query: q({ status: p.status, code: p.code, before: p.before, limit: p.limit }) }).then(parseDataDeletions),
  privacyReviews: (c: OwletlyClient, p?: { ref?: string | null }, o?: Sig) =>
    c.get<unknown>('/ops/v1/connect/privacy-reviews', { ...o, query: q({ ref: p?.ref }) }).then(parsePrivacyReviews),
  connections: (c: OwletlyClient, tid: string, p: Reason & { includeDisconnected?: boolean }, o?: Sig) =>
    c
      .get<unknown>(`${tenantBase(tid)}/connect/connections`, { ...o, query: q({ reason: p.reason, include_disconnected: p.includeDisconnected === false ? 'false' : undefined }) })
      .then((raw) => parseConnections(raw, tid)),
  connection: (c: OwletlyClient, tid: string, cid: string, p: Reason, o?: Sig) =>
    c.get<unknown>(`${tenantBase(tid)}/connect/connections/${enc(cid)}`, { ...o, query: q({ reason: p.reason }) }).then((raw) => parseConnectionDetail(raw, tid)),
  runs: (c: OwletlyClient, tid: string, cid: string, p: Reason & RunsQuery, o?: Sig) =>
    c
      .get<unknown>(`${tenantBase(tid)}/connect/connections/${enc(cid)}/runs`, { ...o, query: q({ reason: p.reason, status: p.status, kind: p.kind, limit: p.limit, cursor: p.cursor }) })
      .then(parseSyncRuns),
  webhooks: (c: OwletlyClient, tid: string, cid: string, p: Reason & InboxQuery, o?: Sig) =>
    c
      .get<unknown>(`${tenantBase(tid)}/connect/connections/${enc(cid)}/webhooks`, { ...o, query: q({ reason: p.reason, status: p.status, topic: p.topic, limit: p.limit, cursor: p.cursor }) })
      .then(parseInbox),
  deadLetters: (c: OwletlyClient, tid: string, cid: string, p: Reason, o?: Sig) =>
    c.get<unknown>(`${tenantBase(tid)}/connect/connections/${enc(cid)}/dead-letters`, { ...o, query: q({ reason: p.reason }) }).then(parseDeadLetters),
  /** The connection's order links, failed imports by default (the SDK's ops.connectOrderLinks; audited). */
  orderLinks: (c: OwletlyClient, tid: string, cid: string, p: Reason & { status: OrderLinkFilter; limit?: number; cursor?: string | null }, o?: Sig) =>
    ops.connectOrderLinks(c, tid, cid, { reason: p.reason || undefined, status: p.status, limit: p.limit, cursor: p.cursor || undefined }, o).then(parseOrderLinks),
  /** Connections of every workspace, disconnected ones included (ids and states; ops.integration.read, not audited). */
  allConnections: (c: OwletlyClient, p: { status?: 'active' | 'paused' | 'error' | 'disconnected'; limit?: number }, o?: Sig) =>
    ops.connectConnections(c, { status: p.status, limit: p.limit }, o).then(parseGlobalConnections),
  meta: (c: OwletlyClient, tid: string, p: Reason, o?: Sig) => c.get<unknown>(`${tenantBase(tid)}/connect/meta`, { ...o, query: q({ reason: p.reason }) }).then((raw) => parseTenantMeta(raw, tid)),
  apiKeys: (c: OwletlyClient, tid: string, p: Reason, o?: Sig) => c.get<unknown>(`${tenantBase(tid)}/api-keys`, { ...o, query: q({ reason: p.reason }) }).then(parseApiKeys),
}

/** Query keys: everything under ['ops', 'connect'] so a connect action can refresh all of it at once. */
export const connectKeys = {
  all: ['ops', 'connect'] as const,
  platforms: () => ['ops', 'connect', 'platforms'] as const,
  appCredentials: () => ['ops', 'connect', 'app-credentials'] as const,
  privacyReviews: () => ['ops', 'connect', 'privacy-reviews'] as const,
  dataDeletions: (p: object) => ['ops', 'connect', 'data-deletions', p] as const,
  tenant: (tid: string) => ['ops', 'connect', 'tenant', tid] as const,
  allConnections: (p: object) => ['ops', 'connect', 'all-connections', p] as const,
}
