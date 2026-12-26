// Connections as connect's ops read APIs answer them: one workspace's (audited) and every workspace's (connectReads.ts).
import { platformLook, type ConnectionRow } from './connect'
import {
  type Obj,
  bool,
  counts,
  dataOf,
  isObj,
  num,
  optNum,
  optStr,
  str,
  strArr,
} from './connectJson'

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

interface ConnectionDetail {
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
