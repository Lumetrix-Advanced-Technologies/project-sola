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
 */
import type { OwletlyClient, Page } from '@owletly/sdk'
import { ops, type FlagState, type Job } from '@owletly/sdk/modules/ops'
import { PLATFORMS, isPlatform, parsePlatformFlag, platformLook, platformOfFlag, type ConnectionRow } from './connect'

// ───────────────────────────── defensive JSON ─────────────────────────────

type Obj = Record<string, unknown>
const isObj = (v: unknown): v is Obj => v !== null && typeof v === 'object' && !Array.isArray(v)
const num = (v: unknown, d = 0): number => (typeof v === 'number' && Number.isFinite(v) ? v : d)
const optNum = (v: unknown): number | null => (typeof v === 'number' && Number.isFinite(v) ? v : null)
const str = (v: unknown, d = ''): string => (typeof v === 'string' ? v : d)
const optStr = (v: unknown): string | null => (typeof v === 'string' && v !== '' ? v : null)
const bool = (v: unknown): boolean => v === true
const optBool = (v: unknown): boolean | null => (typeof v === 'boolean' ? v : null)
const strArr = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : [])
const objArr = (v: unknown): Obj[] => (Array.isArray(v) ? v.filter(isObj) : [])
const counts = (v: unknown): Record<string, number> => {
  const out: Record<string, number> = {}
  if (isObj(v)) for (const [k, n] of Object.entries(v)) if (typeof n === 'number' && Number.isFinite(n)) out[k] = n
  return out
}
const dataOf = (raw: unknown): Obj[] => objArr(isObj(raw) ? raw.data : null)
const nextCursor = (raw: unknown): string | null => (isObj(raw) ? optStr(raw.next_cursor) : null)

/** An actor as the server writes it ("platform_admin:<id> (Owletly Ops)", "user:<id> (Nusrat Jahan)", "seed"): the name. */
export function actorName(s: string | null | undefined): string | null {
  if (!s) return null
  const m = /\(([^()]+)\)\s*$/.exec(s)
  if (m?.[1]) return m[1].trim()
  return /^[a-z_]+:[0-9a-f-]{8,}$/i.test(s) ? null : s
}

// ───────────────────────────── platforms ─────────────────────────────

export interface FlagView {
  key: string
  default: boolean
  /** The global override (null = none: the default applies). */
  global: boolean | null
  effective: boolean
}

/** One platform profile as GET /ops/v1/connect/platforms answers it. */
export interface OpsPlatform {
  platform: string
  name: string
  /** store | marketplace | catalog | sourcing */
  kind: string
  auth: string
  capabilities: string[]
  /** The adapter's pinned API version. */
  api_version: string
  /** The app credentials' override (connect.set_app_credentials api_version), null = the pinned one is used. */
  api_version_override: string | null
  docs: string | null
  live_gate: string | null
  rate_limit: string | null
  scopes: string[]
  regions: string[]
  mode: string
  /** A live adapter is registered in this owletly-core build. */
  live_adapter: boolean
  /** owletly's app at the platform is set (client id stored). */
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

/** One sealed app secret (or extra) as ops sees it: never the value. */
export interface SecretView {
  set: boolean
  /** "••••last4" */
  hint: string | null
  /** The vault key it is sealed with. */
  key_id: string | null
  /** env = read from the OWLETLY_CONNECT_* variable `env`; db = sealed in the database, variable not recorded. */
  source: string | null
  env: string | null
  /** The variable is set on this owletly-core now (null = not compared). */
  env_present: boolean | null
  /** The variable still holds the sealed value (null = cannot be compared). */
  env_matches: boolean | null
  error: string | null
}

function secretView(o: unknown): SecretView {
  const s = isObj(o) ? o : {}
  return {
    set: bool(s.set),
    hint: optStr(s.hint),
    key_id: optStr(s.key_id),
    source: optStr(s.source),
    env: optStr(s.env),
    env_present: optBool(s.env_present),
    env_matches: optBool(s.env_matches),
    error: optStr(s.error),
  }
}

/** owletly's app at one platform (GET /ops/v1/connect/app-credentials). */
export interface AppCredentialView {
  platform: string
  name: string
  configured: boolean
  client_id: string | null
  /** The operator's API version override (null = the adapter's pinned one). */
  api_version: string | null
  client_secret: SecretView
  webhook_secret: SecretView
  /** Public and secret extras, all masked. "*" = the sealed extras could not be opened. */
  extras: Record<string, SecretView>
  /** db (connect.app_credentials) | none */
  source: string
  updated_at: string | null
  updated_by: string | null
  /** The meta_catalog app is owletly's one Meta app. */
  meta_app: boolean
}

export interface AppCredentials {
  data: AppCredentialView[]
  byPlatform: Map<string, AppCredentialView>
  vaultKeyId: string | null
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
      updated_at: optStr(o.updated_at),
      updated_by: optStr(o.updated_by),
      meta_app: bool(o.meta_app),
    }
  })
  return { data, byPlatform: new Map(data.map((d) => [d.platform, d])), vaultKeyId: isObj(raw) ? optStr(raw.vault_key_id) : null }
}

export type Tone = 'ok' | 'degraded' | 'down' | 'neutral'

/**
 * What an operator should know about one sealed value, worst first (runbook §20: env_matches false = the variable
 * changed since it was stored; error = it cannot be opened with the current vault keys).
 */
export function secretState(s: SecretView, currentKey: string | null): { tone: Tone; text: string } {
  if (!s.set) return { tone: 'neutral', text: 'Not set' }
  if (s.error) return { tone: 'down', text: 'Cannot be opened with the current vault keys: check OWLETLY_VAULT_OLD_KEYS.' }
  if (s.env && s.env_matches === false) return { tone: 'degraded', text: `${s.env} changed since it was stored: run Set app credentials again.` }
  if (s.env && s.env_present === false) return { tone: 'degraded', text: `${s.env} is no longer set on owletly-core. The sealed copy still works.` }
  if (s.key_id && currentKey && s.key_id !== currentKey) return { tone: 'degraded', text: `Sealed with an older vault key (${s.key_id}): run Re-seal every secret.` }
  if (s.env) return { tone: 'ok', text: s.env_matches ? `From ${s.env}, still the same value.` : `From ${s.env}.` }
  return { tone: 'ok', text: 'Sealed in the database. The variable it came from was not recorded.' }
}

/** The worst state among an app's secrets (for the card's badge). */
export function appCredentialTone(a: AppCredentialView, currentKey: string | null): Tone {
  if (!a.configured) return 'neutral'
  const rank: Record<Tone, number> = { down: 0, degraded: 1, ok: 2, neutral: 3 }
  const all = [a.client_secret, a.webhook_secret, ...Object.values(a.extras)].filter((s) => s.set).map((s) => secretState(s, currentKey).tone)
  return all.sort((x, y) => rank[x] - rank[y])[0] ?? 'ok'
}

// ───────────────────────────── one workspace: connections ─────────────────────────────

export interface ConnectionHealthView {
  status: string
  last_success_at: string | null
  lag_seconds: number | null
  runs_24h: number
  failed_24h: number
  error_rate: number
  consecutive_failures: number
  rate_limited: boolean
  rate_limited_until: string | null
  dirty_links: number
  dead_webhooks: number
  open_alerts: number
}

export interface CredentialHint {
  token_hint: string | null
  key_id: string | null
  scopes: string[]
  expires_at: string | null
  refreshed_at: string | null
  refreshable: boolean
}

export interface PrivacyReviewFlag {
  /** meta_data_deletion */
  reason: string
  /** The request's confirmation code. */
  ref: string
  at: string | null
  /** The operator decides by then (P2i: meta_deletion_review_days after the request). */
  due_at: string | null
  /** The catalog was disconnected automatically (P2i, NEW-16); the owner may reconnect it in one click. */
  disconnected_at: string | null
}

/** True when the operator's deadline for a privacy review has passed (no deadline: never overdue). */
export function privacyReviewOverdue(f: Pick<PrivacyReviewFlag, 'due_at'>, now: number = Date.now()): boolean {
  return Boolean(f.due_at && Date.parse(f.due_at) < now)
}

/** A connection as connect's API views it (never a token: hints only). */
export interface OpsConnection {
  id: string
  tenant_id: string
  platform: string
  platform_name: string
  mode: string
  status: string
  display_name: string
  external_account_id: string
  external_account_name: string
  shop_domain: string | null
  currency: string | null
  api_version: string
  pause_reason: string | null
  ops_killed: boolean
  ops_killed_reason: string | null
  last_success_at: string | null
  last_error_code: string | null
  last_error: string | null
  last_error_at: string | null
  consecutive_failures: number
  rate_limited_until: string | null
  connected_by: string | null
  connected_at: string | null
  disconnected_at: string | null
  reconnected_at: string | null
  credential_kind: string
  webhooks_url: string | null
  webhooks_at: string | null
  webhooks_error: string | null
  sync: Record<string, boolean>
  credentials: CredentialHint | null
  health: ConnectionHealthView | null
  privacy_review: PrivacyReviewFlag | null
  /** NEW-35 (D-1117): an operator's account-move window is open until then (the owner's reconnect may sign in elsewhere). */
  account_move_until: string | null
  /** The platform account the connection had before its last move. */
  moved_from_account: string | null
}

function healthView(o: unknown): ConnectionHealthView | null {
  if (!isObj(o)) return null
  return {
    status: str(o.status),
    last_success_at: optStr(o.last_success_at),
    lag_seconds: optNum(o.lag_seconds),
    runs_24h: num(o.runs_24h),
    failed_24h: num(o.failed_24h),
    error_rate: num(o.error_rate),
    consecutive_failures: num(o.consecutive_failures),
    rate_limited: bool(o.rate_limited),
    rate_limited_until: optStr(o.rate_limited_until),
    dirty_links: num(o.dirty_links),
    dead_webhooks: num(o.dead_webhooks),
    open_alerts: num(o.open_alerts),
  }
}

function privacyReviewFlag(o: unknown): PrivacyReviewFlag | null {
  if (!isObj(o)) return null
  return { reason: str(o.reason), ref: str(o.ref), at: optStr(o.at), due_at: optStr(o.due_at), disconnected_at: optStr(o.disconnected_at) }
}

export function parseConnection(o: Obj, tenantId: string): OpsConnection {
  const settings = isObj(o.settings) ? o.settings : {}
  const sync: Record<string, boolean> = {}
  if (isObj(settings.sync)) for (const [k, v] of Object.entries(settings.sync)) if (typeof v === 'boolean') sync[k] = v
  const cr = isObj(o.credentials) ? o.credentials : null
  return {
    id: str(o.id),
    tenant_id: tenantId,
    platform: str(o.platform),
    platform_name: str(o.platform_name, platformLook(str(o.platform)).short),
    mode: str(o.mode),
    status: str(o.status),
    display_name: str(o.display_name),
    external_account_id: str(o.external_account_id),
    external_account_name: str(o.external_account_name),
    shop_domain: optStr(o.shop_domain),
    currency: optStr(o.currency),
    api_version: str(o.api_version),
    pause_reason: optStr(o.pause_reason),
    ops_killed: bool(o.ops_killed),
    ops_killed_reason: optStr(o.ops_killed_reason),
    last_success_at: optStr(o.last_success_at),
    last_error_code: optStr(o.last_error_code),
    last_error: optStr(o.last_error),
    last_error_at: optStr(o.last_error_at),
    consecutive_failures: num(o.consecutive_failures),
    rate_limited_until: optStr(o.rate_limited_until),
    connected_by: optStr(o.connected_by),
    connected_at: optStr(o.connected_at),
    disconnected_at: optStr(o.disconnected_at),
    reconnected_at: optStr(o.reconnected_at),
    credential_kind: str(o.credential_kind),
    webhooks_url: optStr(o.webhooks_url),
    webhooks_at: optStr(o.webhooks_at),
    webhooks_error: optStr(o.webhooks_error),
    sync,
    credentials: cr
      ? { token_hint: optStr(cr.token_hint), key_id: optStr(cr.key_id), scopes: strArr(cr.scopes), expires_at: optStr(cr.expires_at), refreshed_at: optStr(cr.refreshed_at), refreshable: bool(cr.refreshable) }
      : null,
    health: healthView(o.health),
    privacy_review: privacyReviewFlag(o.privacy_review),
    account_move_until: optStr(o.account_move_until),
    moved_from_account: optStr(o.moved_from_account),
  }
}

export function parseConnections(raw: unknown, tenantId: string): OpsConnection[] {
  return dataOf(raw)
    .map((o) => parseConnection(o, tenantId))
    .filter((c) => c.id !== '')
}

/** The same counters the cross-workspace health rows carry, so one verdict rule (D-870) serves both lists. */
export function connectionAsRow(c: OpsConnection): ConnectionRow {
  const h = c.health
  return {
    tenant_id: c.tenant_id,
    connection_id: c.id,
    platform: c.platform,
    mode: c.mode,
    status: c.status,
    ops_killed: c.ops_killed,
    last_success_at: h?.last_success_at ?? c.last_success_at,
    lag_seconds: h?.lag_seconds ?? null,
    last_error_code: c.last_error_code,
    consecutive_failures: h?.consecutive_failures ?? c.consecutive_failures,
    rate_limited_until: h?.rate_limited_until ?? c.rate_limited_until,
    runs_24h: h?.runs_24h ?? 0,
    failed_24h: h?.failed_24h ?? 0,
    error_rate: h?.error_rate ?? 0,
    dead_webhooks: h?.dead_webhooks ?? 0,
    dirty_links: h?.dirty_links ?? 0,
    open_alerts: h?.open_alerts ?? 0,
  }
}

export interface ConnectionCounts {
  /** imported | failed | skipped */
  order_links: Record<string, number>
  /** linked | proposed | unmatched | ignored */
  listing_links: Record<string, number>
  open_alerts: number
  privacy_requests_open: number
  /** received | processed | ignored | failed | dead */
  webhooks: Record<string, number>
  runs_24h: number
  failed_runs_24h: number
}

export interface ConnectionDetail {
  connection: OpsConnection
  counts: ConnectionCounts
}

export function parseConnectionDetail(raw: unknown, tenantId: string): ConnectionDetail | null {
  if (!isObj(raw) || !isObj(raw.connection)) return null
  const n = isObj(raw.counts) ? raw.counts : {}
  return {
    connection: parseConnection(raw.connection, tenantId),
    counts: {
      order_links: counts(n.order_links),
      listing_links: counts(n.listing_links),
      open_alerts: num(n.open_alerts),
      privacy_requests_open: num(n.privacy_requests_open),
      webhooks: counts(n.webhooks),
      runs_24h: num(n.runs_24h),
      failed_runs_24h: num(n.failed_runs_24h),
    },
  }
}

// ───────────────────────────── sync runs ─────────────────────────────

export interface RunItemError {
  ref: string | null
  code: string
  message: string | null
}

export interface SyncRunView {
  id: string
  kind: string
  trigger: string
  /** running | succeeded | partial | failed | rate_limited | skipped */
  status: string
  items_ok: number
  items_failed: number
  error_code: string | null
  error: string | null
  item_errors: RunItemError[]
  /** The run's other details (topic, external order id, ready_to_ship…), without item_errors and paging bookkeeping. */
  detail: Record<string, string>
  started_at: string
  finished_at: string | null
}

/** Paging bookkeeping of a run, not worth an operator's attention. */
const RUN_DETAIL_HIDDEN = new Set(['item_errors', 'more', 'cursor'])

function scalarDetail(o: unknown): Record<string, string> {
  const out: Record<string, string> = {}
  if (!isObj(o)) return out
  for (const [k, v] of Object.entries(o)) {
    if (RUN_DETAIL_HIDDEN.has(k)) continue
    if (typeof v === 'string' || typeof v === 'number' || typeof v === 'boolean') out[k] = String(v)
  }
  return out
}

export function parseSyncRuns(raw: unknown): Page<SyncRunView> {
  const data = dataOf(raw).map((o) => {
    const d = isObj(o.detail) ? o.detail : {}
    return {
      id: str(o.id),
      kind: str(o.kind),
      trigger: str(o.trigger),
      status: str(o.status),
      items_ok: num(o.items_ok),
      items_failed: num(o.items_failed),
      error_code: optStr(o.error_code),
      error: optStr(o.error),
      item_errors: objArr(d.item_errors).map((e) => ({ ref: optStr(e.ref), code: str(e.code, 'error'), message: optStr(e.message) })),
      detail: scalarDetail(d),
      started_at: str(o.started_at),
      finished_at: optStr(o.finished_at),
    }
  })
  return { data, next_cursor: nextCursor(raw) }
}

export const RUN_KIND_LABEL: Record<string, string> = {
  orders_pull: 'Pull orders',
  inventory_push: 'Push stock',
  catalog_pull: 'Read listings',
  catalog_push: 'Publish products',
  payouts_pull: 'Pull payouts',
  webhook: 'Process webhook',
  fulfillment_push: 'Send tracking or ready to ship',
  token_refresh: 'Renew access token',
}

export const RUN_STATUSES = ['failed', 'partial', 'rate_limited', 'succeeded', 'running', 'skipped'] as const

export const RUN_STATUS_LOOK: Record<string, { label: string; tone: Tone | 'info' }> = {
  succeeded: { label: 'Succeeded', tone: 'ok' },
  partial: { label: 'Partly failed', tone: 'degraded' },
  failed: { label: 'Failed', tone: 'down' },
  rate_limited: { label: 'Rate-limited', tone: 'degraded' },
  running: { label: 'Running', tone: 'info' },
  skipped: { label: 'Skipped', tone: 'neutral' },
}

export const runKindLabel = (k: string) => RUN_KIND_LABEL[k] ?? k.replace(/_/g, ' ')

// ───────────────────────────── webhook inbox ─────────────────────────────

export interface InboxRow {
  id: string
  connection_id: string
  platform: string
  event_id: string
  topic: string
  object_id: string | null
  /** received | processed | ignored | failed | dead */
  status: string
  attempts: number
  error: string | null
  body_retained: boolean
  received_at: string
  processed_at: string | null
  replayable: boolean
  /** connection_disconnected | pending | privacy_body_gone | uninstall_is_final */
  replay_blocked: string | null
}

function inboxRow(o: Obj): InboxRow {
  return {
    id: str(o.id),
    connection_id: str(o.connection_id),
    platform: str(o.platform),
    event_id: str(o.event_id),
    topic: str(o.topic),
    object_id: optStr(o.object_id),
    status: str(o.status),
    attempts: num(o.attempts),
    error: optStr(o.error),
    body_retained: bool(o.body_retained),
    received_at: str(o.received_at),
    processed_at: optStr(o.processed_at),
    replayable: bool(o.replayable),
    replay_blocked: optStr(o.replay_blocked),
  }
}

export function parseInbox(raw: unknown): Page<InboxRow> {
  return { data: dataOf(raw).map(inboxRow), next_cursor: nextCursor(raw) }
}

export const INBOX_STATUSES = ['failed', 'dead', 'ignored', 'received', 'processed'] as const

export const INBOX_STATUS_LOOK: Record<string, { label: string; tone: Tone | 'info' }> = {
  received: { label: 'Waiting', tone: 'info' },
  processed: { label: 'Processed', tone: 'ok' },
  ignored: { label: 'Ignored', tone: 'neutral' },
  failed: { label: 'Failed, retrying', tone: 'degraded' },
  dead: { label: 'Dead', tone: 'down' },
}

/** The webhook topics connect's adapters report (commerce types.go). */
export const WEBHOOK_TOPICS = [
  'order.created',
  'order.updated',
  'order.cancelled',
  'listing.updated',
  'listing.deleted',
  'inventory.updated',
  'payout.created',
  'app.uninstalled',
  'customer.data_request',
  'customer.redact',
  'shop.redact',
] as const

const REPLAY_BLOCKED_TEXT: Record<string, string> = {
  connection_disconnected: 'Its connection is disconnected: Owletly has no access left to pull the object again.',
  pending: 'Not processed yet: a job is on it. Replay once it has finished.',
  privacy_body_gone: 'A privacy webhook whose body is gone (retention window). Ask the platform to send it again.',
  uninstall_is_final: 'An uninstall is final: the owner reconnects instead.',
}

export function replayBlockedText(code: string | null): string {
  if (!code) return 'This webhook cannot be replayed.'
  return REPLAY_BLOCKED_TEXT[code] ?? `This webhook cannot be replayed (${code}).`
}

// ───────────────────────────── dead letters ─────────────────────────────

export interface DeadLettersView {
  webhooks: InboxRow[]
  /** More dead webhooks exist than the first page shows. */
  moreWebhooks: boolean
  /** Dead connect.* jobs of this connection (newest first, at most 50). */
  jobs: Job[]
}

export function parseDeadLetters(raw: unknown): DeadLettersView {
  const o = isObj(raw) ? raw : {}
  const hooks = parseInbox(o.webhooks)
  return { webhooks: hooks.data, moreWebhooks: Boolean(hooks.next_cursor), jobs: objArr(o.jobs) as unknown as Job[] }
}

// ───────────────────────────── order imports (order links) ─────────────────────────────

/** One order the channel sent and what became of it (never buyer data). */
export interface OrderLinkView {
  id: string
  external_order_id: string
  /** The channel's order number (#1042), when it has one. */
  external_number: string | null
  /** The owletly order, once imported. */
  order_id: string | null
  /** imported | failed | skipped */
  state: string
  /** Why the import failed ("unlinked_listing: …"); kept on a dismissed order too. */
  import_error: string | null
  attempts: number
  /** Why a skipped order was not imported: dismissed | history_closed | history_too_old | test_order */
  skip_reason: string | null
  external_status: string | null
  /** The actor as the server wrote it ("platform_admin:<id> (Owletly Ops)", "user:<id> (Nusrat Jahan)"). */
  dismissed_by: string | null
  dismissed_reason: string | null
  dismissed_at: string | null
  /** What owletly still owes the channel or could not apply: a status sync, tracking, ready to ship. */
  status_sync_error: string | null
  fulfillment_error: string | null
  rts_error: string | null
  created_at: string
  last_synced_at: string | null
  /** NEW-33 (D-1115): the channel collected the buyer's money, so it may already have paid the order out. */
  platform_collected: boolean
  /** The owner asked to dismiss a failed import the channel may have paid out: ops decides. */
  dismiss_requested_at: string | null
  dismiss_requested_by: string | null
  dismiss_request_reason: string | null
}

export function parseOrderLinks(raw: unknown): Page<OrderLinkView> {
  const data = dataOf(raw)
    .map((o) => ({
      id: str(o.id),
      external_order_id: str(o.external_order_id),
      external_number: optStr(o.external_number),
      order_id: optStr(o.order_id),
      state: str(o.state),
      import_error: optStr(o.import_error),
      attempts: num(o.attempts),
      skip_reason: optStr(o.skip_reason),
      external_status: optStr(o.external_status),
      dismissed_by: optStr(o.dismissed_by),
      dismissed_reason: optStr(o.dismissed_reason),
      dismissed_at: optStr(o.dismissed_at),
      status_sync_error: optStr(o.status_sync_error),
      fulfillment_error: optStr(o.fulfillment_error),
      rts_error: optStr(o.rts_error),
      created_at: str(o.created_at),
      last_synced_at: optStr(o.last_synced_at),
      platform_collected: bool(o.platform_collected),
      dismiss_requested_at: optStr(o.dismiss_requested_at),
      dismiss_requested_by: optStr(o.dismiss_requested_by),
      dismiss_request_reason: optStr(o.dismiss_request_reason),
    }))
    .filter((l) => l.id !== '')
  return { data, next_cursor: nextCursor(raw) }
}

/** The order-links read filters on the link's state; `all` lists every state. The server's default is failed. */
export type OrderLinkFilter = 'failed' | 'skipped' | 'imported' | 'all'

export const ORDER_LINK_STATE_LOOK: Record<string, { label: string; tone: Tone | 'info' }> = {
  failed: { label: 'Not imported', tone: 'down' },
  skipped: { label: 'Left out', tone: 'neutral' },
  imported: { label: 'Imported', tone: 'ok' },
}

/** The channel's order number, else its id: what an owner quotes when asking ops to dismiss an import. */
export const orderLabel = (l: Pick<OrderLinkView, 'external_number' | 'external_order_id'>) => l.external_number || l.external_order_id

/** Why a left-out order was not imported, for an operator (by design for history and test orders; dismissed = given up on). */
export function skipSentence(l: Pick<OrderLinkView, 'skip_reason' | 'dismissed_by' | 'dismissed_reason' | 'external_status'>): string {
  switch (l.skip_reason) {
    case 'dismissed': {
      const raw = l.dismissed_by ?? ''
      const named = actorName(raw)
      const name = named && named !== raw ? named : null // actorName passes an unknown shape through as it is
      const who = raw.startsWith('platform_admin:')
        ? `${name ?? 'an operator'} (Owletly operations)`
        : raw.startsWith('api_key:')
          ? name
            ? `the API key “${name}”`
            : 'an API key'
          : (name ?? 'someone in the workspace')
      const why = l.dismissed_reason?.trim()
      return `Dismissed by ${who}${why ? `: “${why}”` : ''}. It is never imported, even if the channel sends it again.`
    }
    case 'history_closed':
      return 'Already finished before the connection: left out by the history policy (its stock and money moved outside Owletly).'
    case 'history_too_old':
      return 'Placed more than 30 days before the connection: left out by the history policy.'
    case 'test_order':
      return 'A test order (the channel’s test mode or test gateway): never imported.'
    case null:
    case '':
      return l.external_status === 'cancelled' || l.external_status === 'refunded' ? 'Cancelled on the channel before Owletly saw it: nothing to reserve or book.' : 'Not imported.'
    default:
      return `Not imported (${l.skip_reason}).`
  }
}

/** What owletly still owes the channel for an imported order (retried until it succeeds), in one line; null when nothing. */
export function owedSentence(l: Pick<OrderLinkView, 'status_sync_error' | 'fulfillment_error' | 'rts_error'>): string | null {
  const bits = [
    l.fulfillment_error ? `tracking not sent yet (${l.fulfillment_error})` : '',
    l.rts_error ? `ready to ship not accepted yet (${l.rts_error})` : '',
    l.status_sync_error ? `the channel’s latest status not applied yet (${l.status_sync_error})` : '',
  ].filter(Boolean)
  return bits.length ? `${bits.join('; ')}. Retried by itself.` : null
}

// ───────────────────────────── connections of every workspace ─────────────────────────────

/** A connection in the cross-workspace list (GET /ops/v1/connect/connections): ids and states, no names. */
export interface GlobalConnection {
  tenant_id: string
  connection_id: string
  platform: string
  status: string
  mode: string
  connected_at: string
  disconnected_at: string | null
  last_error_code: string | null
  ops_killed: boolean
  failed_imports: number
}

export function parseGlobalConnections(raw: unknown): GlobalConnection[] {
  return dataOf(raw)
    .map((o) => ({
      tenant_id: str(o.tenant_id),
      connection_id: str(o.connection_id),
      platform: str(o.platform),
      status: str(o.status),
      mode: str(o.mode),
      connected_at: str(o.connected_at),
      disconnected_at: optStr(o.disconnected_at),
      last_error_code: optStr(o.last_error_code),
      ops_killed: bool(o.ops_killed),
      failed_imports: num(o.failed_imports),
    }))
    .filter((c) => c.connection_id !== '' && c.tenant_id !== '')
}

/** A connection the health check does not report (a disconnected one) as a row: no sync counters, nothing lagging. */
export function globalAsRow(g: GlobalConnection): ConnectionRow {
  return {
    tenant_id: g.tenant_id,
    connection_id: g.connection_id,
    platform: g.platform,
    mode: g.mode,
    status: g.status,
    ops_killed: g.ops_killed,
    last_success_at: null,
    lag_seconds: null,
    last_error_code: g.last_error_code,
    consecutive_failures: 0,
    rate_limited_until: null,
    runs_24h: 0,
    failed_24h: 0,
    error_rate: 0,
    dead_webhooks: 0,
    dirty_links: 0,
    open_alerts: 0,
  }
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

export interface TenantMetaView {
  mode: string
  enabled: boolean
  app_ready: boolean
  /** connect_app_credentials | closer_settings | null */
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
  connect_app_credentials: 'Owletly’s Meta app (App credentials)',
  closer_settings: 'closer’s development settings (fallback)',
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

export interface MetaDeletionPage {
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
