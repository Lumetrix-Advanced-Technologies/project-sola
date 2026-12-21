/**
 * owletly connect, as ops sees it (ADR-0025, kb/architecture/modules/connect.md, kb/runbooks/connect.md).
 *
 * Everything here is pure. The cross-workspace picture comes from the generic control plane, all under /ops/v1:
 *   - GET /modules/connect   → health.details (connections, counts, open_platform, mode, vault key), flags, actions
 *   - GET /modules/closer    → health.details.meta_connect (per workspace Meta counters, Graph version)
 *   - GET /modules/identity  → health.details.active_api_keys
 *   - GET /audit             → the assistants' MCP write calls (an audit trail by nature)
 * connect's own ops read APIs (platform profiles, app credentials, one workspace's connections, runs, webhook inbox,
 * dead letters, Meta and API keys, data deletion requests, privacy reviews) are typed in ./connectReads.ts; since run 4
 * nothing is rebuilt from audit entries any more (D-869 retired).
 * The health documents are untyped JSON (`details: Record<string, unknown>`), so every read is defensive.
 */
import type { AuditEntry, Job } from '@owletly/sdk/modules/ops'

// ───────────────────────────── platforms ─────────────────────────────

/** The eight commerce platforms, in the console's gallery order (stores, marketplaces, catalogs, sourcing). */
export const PLATFORMS = ['shopify', 'woocommerce', 'daraz', 'amazon', 'whop', 'google_merchant', 'meta_catalog', 'aliexpress'] as const
export type PlatformKey = (typeof PLATFORMS)[number]

export interface PlatformLook {
  /** Short name for tables. The manifest's own name (from the flag) is used where it exists. */
  short: string
  /** Two letters on a colour: a plain tile, never the platform's logo (as in the console). */
  monogram: string
  bg: string
  fg: string
  /** The adapter's document in the knowledge base (pinned API version, gate, contract tests). */
  doc: string
  /** What the client id is called at this platform (the app credentials form). */
  clientIdLabel: string
}

export const PLATFORM_LOOK: Record<PlatformKey, PlatformLook> = {
  shopify: { short: 'Shopify', monogram: 'Sh', bg: '#2F6B2A', fg: '#FFFFFF', doc: 'architecture/integrations/shopify.md', clientIdLabel: 'Client id (API key)' },
  woocommerce: { short: 'WooCommerce', monogram: 'Wo', bg: '#6B3FA0', fg: '#FFFFFF', doc: 'architecture/integrations/woocommerce.md', clientIdLabel: 'App name or client id' },
  daraz: { short: 'Daraz', monogram: 'Da', bg: '#C2410C', fg: '#FFFFFF', doc: 'architecture/integrations/daraz.md', clientIdLabel: 'App key' },
  amazon: { short: 'Amazon', monogram: 'Am', bg: '#232F3E', fg: '#FFB547', doc: 'architecture/integrations/amazon.md', clientIdLabel: 'LWA client id' },
  whop: { short: 'Whop', monogram: 'Wh', bg: '#B9381A', fg: '#FFFFFF', doc: 'architecture/integrations/whop.md', clientIdLabel: 'Client id' },
  google_merchant: { short: 'Google Merchant', monogram: 'Go', bg: '#1A56C4', fg: '#FFFFFF', doc: 'architecture/integrations/google-merchant.md', clientIdLabel: 'OAuth client id' },
  meta_catalog: { short: 'Meta catalog', monogram: 'Mc', bg: '#0B57D0', fg: '#FFFFFF', doc: 'architecture/integrations/meta.md', clientIdLabel: 'Meta app id' },
  aliexpress: { short: 'AliExpress', monogram: 'Ae', bg: '#B91C1C', fg: '#FFFFFF', doc: 'architecture/integrations/aliexpress.md', clientIdLabel: 'App key' },
}

export function isPlatform(p: string): p is PlatformKey {
  return (PLATFORMS as readonly string[]).includes(p)
}

export function platformLook(p: string): PlatformLook {
  if (isPlatform(p)) return PLATFORM_LOOK[p]
  return { short: p, monogram: p.slice(0, 2).replace(/^./, (c) => c.toUpperCase()), bg: '#415F62', fg: '#FFFFFF', doc: 'architecture/modules/connect.md', clientIdLabel: 'Client id' }
}

export const platformFlagKey = (p: string) => `connect.${p}.enabled`

/** "connect.daraz.enabled" → "daraz"; null for any other flag. */
export function platformOfFlag(key: string): string | null {
  const m = /^connect\.([a-z_]+)\.enabled$/.exec(key)
  return m ? (m[1] ?? null) : null
}

/**
 * The platform's display name and live gate, as the manifest words them in the flag description (connect module.go):
 * "Kill switch / live gate for <Name>: … gate is cleared (<gate>) and an operator switches it on."
 */
export function parsePlatformFlag(description: string): { name: string | null; gate: string | null } {
  const name = /^Kill switch \/ live gate for (.+?): /.exec(description)?.[1] ?? null
  const gate = /gate is cleared \(([\s\S]*)\) and an operator switches it on\.?\s*$/.exec(description)?.[1]?.trim() ?? null
  return { name, gate: gate || null }
}

/** The founders' gate codes (F-1 … F-6) mentioned in a gate text. */
export function gateCodes(gate: string | null): string[] {
  if (!gate) return []
  return [...new Set(gate.match(/F-\d+/g) ?? [])]
}

// ───────────────────────────── defensive JSON ─────────────────────────────

type Obj = Record<string, unknown>
const isObj = (v: unknown): v is Obj => v !== null && typeof v === 'object' && !Array.isArray(v)
const num = (v: unknown, d = 0): number => (typeof v === 'number' && Number.isFinite(v) ? v : d)
const optNum = (v: unknown): number | null => (typeof v === 'number' && Number.isFinite(v) ? v : null)
const str = (v: unknown, d = ''): string => (typeof v === 'string' ? v : d)
const optStr = (v: unknown): string | null => (typeof v === 'string' && v !== '' ? v : null)
const bool = (v: unknown): boolean => v === true
const strArr = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : [])
const objArr = (v: unknown): Obj[] => (Array.isArray(v) ? v.filter(isObj) : [])

// ───────────────────────────── connect health ─────────────────────────────

/** One connection as GET /ops/v1/modules/connect reports it (connect.health_rows: ids and counters only). */
export interface ConnectionRow {
  tenant_id: string
  connection_id: string
  platform: string
  mode: string
  status: string
  ops_killed: boolean
  last_success_at: string | null
  lag_seconds: number | null
  last_error_code: string | null
  consecutive_failures: number
  rate_limited_until: string | null
  runs_24h: number
  failed_24h: number
  error_rate: number
  dead_webhooks: number
  dirty_links: number
  open_alerts: number
}

export interface OpenPlatformTenant {
  tenant_id: string
  webhook_endpoints: number
  endpoints_failing: number
  endpoints_disabled: number
  endpoints_auto_disabled: number
  deliveries_pending: number
  deliveries_failed_24h: number
  mcp_requests_24h: number
  mcp_tool_calls_24h: number
  mcp_errors_24h: number
  mcp_refused_24h: number
  mcp_rate_limited_24h: number
  mcp_error_rate: number
  mcp_last_call_at: string | null
}

/** A failing or disabled outbound endpoint: the host only (a path may carry the receiver's own secret). */
export interface ProblemEndpoint {
  tenant_id: string
  endpoint_id: string
  host: string
  status: string
  disabled_reason: string | null
  consecutive_failures: number
  failing_since: string | null
  last_error: string | null
}

export interface OpenPlatformHealth {
  tenants: OpenPlatformTenant[]
  problem_endpoints: ProblemEndpoint[]
  totals: Record<string, number>
}

export interface ConnectHealth {
  status: string
  /** "simulator" or "live" (OWLETLY_INTEGRATIONS_MODE). */
  mode: string
  /** Platforms whose live adapter is compiled in. */
  liveAdapters: string[]
  /** Platforms whose flag is off globally. */
  platformsDisabled: string[]
  vaultKeyId: string | null
  connections: ConnectionRow[]
  counts: { connections: number; errored: number; rate_limited: number; dead_webhooks: number }
  openPlatform: OpenPlatformHealth | null
  openPlatformError: string | null
  error: string | null
}

function connectionRow(o: Obj): ConnectionRow {
  return {
    tenant_id: str(o.tenant_id),
    connection_id: str(o.connection_id),
    platform: str(o.platform),
    mode: str(o.mode),
    status: str(o.status),
    ops_killed: bool(o.ops_killed),
    last_success_at: optStr(o.last_success_at),
    lag_seconds: optNum(o.lag_seconds),
    last_error_code: optStr(o.last_error_code),
    consecutive_failures: num(o.consecutive_failures),
    rate_limited_until: optStr(o.rate_limited_until),
    runs_24h: num(o.runs_24h),
    failed_24h: num(o.failed_24h),
    error_rate: num(o.error_rate),
    dead_webhooks: num(o.dead_webhooks),
    dirty_links: num(o.dirty_links),
    open_alerts: num(o.open_alerts),
  }
}

function openPlatformTenant(o: Obj): OpenPlatformTenant {
  return {
    tenant_id: str(o.tenant_id),
    webhook_endpoints: num(o.webhook_endpoints),
    endpoints_failing: num(o.endpoints_failing),
    endpoints_disabled: num(o.endpoints_disabled),
    endpoints_auto_disabled: num(o.endpoints_auto_disabled),
    deliveries_pending: num(o.deliveries_pending),
    deliveries_failed_24h: num(o.deliveries_failed_24h),
    mcp_requests_24h: num(o.mcp_requests_24h),
    mcp_tool_calls_24h: num(o.mcp_tool_calls_24h),
    mcp_errors_24h: num(o.mcp_errors_24h),
    mcp_refused_24h: num(o.mcp_refused_24h),
    mcp_rate_limited_24h: num(o.mcp_rate_limited_24h),
    mcp_error_rate: num(o.mcp_error_rate),
    mcp_last_call_at: optStr(o.mcp_last_call_at),
  }
}

function problemEndpoint(o: Obj): ProblemEndpoint {
  return {
    tenant_id: str(o.tenant_id),
    endpoint_id: str(o.endpoint_id),
    host: str(o.host),
    status: str(o.status),
    disabled_reason: optStr(o.disabled_reason),
    consecutive_failures: num(o.consecutive_failures),
    failing_since: optStr(o.failing_since),
    last_error: optStr(o.last_error),
  }
}

export function parseConnectHealth(health: { status?: string; details?: unknown } | null | undefined): ConnectHealth {
  const d = isObj(health?.details) ? health.details : {}
  const counts = isObj(d.counts) ? d.counts : {}
  const op = isObj(d.open_platform) ? d.open_platform : null
  const totals: Record<string, number> = {}
  if (op && isObj(op.totals)) for (const [k, v] of Object.entries(op.totals)) totals[k] = num(v)
  const connections = objArr(d.connections).map(connectionRow)
  return {
    status: str(health?.status, 'unknown'),
    mode: str(d.integrations_mode, 'unknown'),
    liveAdapters: strArr(d.live_adapters),
    platformsDisabled: strArr(d.platforms_disabled),
    vaultKeyId: optStr(d.vault_key_id),
    connections,
    counts: {
      connections: num(counts.connections, connections.length),
      errored: num(counts.errored),
      rate_limited: num(counts.rate_limited),
      dead_webhooks: num(counts.dead_webhooks),
    },
    openPlatform: op ? { tenants: objArr(op.tenants).map(openPlatformTenant), problem_endpoints: objArr(op.problem_endpoints).map(problemEndpoint), totals } : null,
    openPlatformError: optStr(d.open_platform_error),
    error: optStr(d.error),
  }
}

// ───────────────────────────── connection verdicts ─────────────────────────────

export type ConnLevel = 'ok' | 'degraded' | 'down' | 'paused'

export interface ConnVerdict {
  level: ConnLevel
  /** Plain sentences: why, most important first. Empty when healthy. */
  reasons: string[]
}

/** Lag beyond which a syncing connection reads as lagging: six orders polls, and never under 15 minutes. */
export function lagLimitSeconds(ordersPollSeconds: number | null | undefined): number {
  const poll = typeof ordersPollSeconds === 'number' && ordersPollSeconds > 0 ? ordersPollSeconds : 300
  return Math.max(900, poll * 6)
}

const ERROR_CODE_TEXT: Record<string, string> = {
  reconnect_required: 'The platform no longer accepts Owletly’s access: the owner must connect it again.',
  app_uninstalled: 'The owner uninstalled Owletly’s app at the platform: they must connect it again.',
  too_many_failures: 'Stopped after too many failed syncs: fix the cause, then the owner resumes it.',
  channel_unauthorized: 'The platform refused Owletly’s token: the owner must connect it again.',
}

export function errorCodeText(code: string | null): string | null {
  if (!code) return null
  return ERROR_CODE_TEXT[code] ?? null
}

function fmtDuration(s: number): string {
  const v = Math.max(0, Math.round(s))
  if (v < 60) return `${v} s`
  const m = Math.round(v / 60)
  if (m < 60) return `${m} min`
  const h = Math.floor(m / 60)
  if (h < 48) return m % 60 ? `${h} h ${m % 60} min` : `${h} h`
  return `${Math.round(h / 24)} days`
}

/**
 * What an operator should think of one connection, by the runbook's rules (runbooks/connect.md §3): down = error or
 * disconnected; paused = the owner's pause, the per-connection kill switch or the platform's flag; degraded = failures
 * in a row, throttling, dead webhooks, an error rate above 20 % or no successful sync for longer than the lag limit.
 */
export function connectionVerdict(c: ConnectionRow, opts: { now: number; platformOff?: boolean; lagLimit?: number }): ConnVerdict {
  const name = platformLook(c.platform).short
  if (c.status === 'disconnected') return { level: 'down', reasons: ['Disconnected. Orders, payouts and books entries stay.'] }
  if (c.status === 'error') {
    return { level: 'down', reasons: [errorCodeText(c.last_error_code) ?? `In error${c.last_error_code ? ` (${c.last_error_code})` : ''}: syncing stopped.`] }
  }
  const paused: string[] = []
  if (c.ops_killed) paused.push('Stopped by operations (this connection’s kill switch). Cursors are kept; nothing is lost.')
  if (opts.platformOff) paused.push(`${name} is switched off for every workspace (its flag).`)
  if (c.status === 'paused') paused.push('Paused by the owner in the console.')
  if (paused.length) return { level: 'paused', reasons: paused }

  const reasons: string[] = []
  if (c.consecutive_failures > 0) reasons.push(`${c.consecutive_failures === 1 ? 'The last sync' : `The last ${c.consecutive_failures} syncs`} failed${c.last_error_code ? ` (${c.last_error_code})` : ''}.`)
  if (c.rate_limited_until && Date.parse(c.rate_limited_until) > opts.now) reasons.push(`${name} asked Owletly to slow down; syncing resumes by itself.`)
  if (c.dead_webhooks > 0) reasons.push(`${c.dead_webhooks} ${c.dead_webhooks === 1 ? 'webhook' : 'webhooks'} could not be processed (dead letters).`)
  if (c.runs_24h > 0 && c.error_rate > 0.2) reasons.push(`${Math.round(c.error_rate * 100)} % of syncs failed in the last 24 hours.`)
  const limit = opts.lagLimit ?? lagLimitSeconds(null)
  if (c.lag_seconds !== null && c.lag_seconds > limit) reasons.push(`No successful sync for ${fmtDuration(c.lag_seconds)}.`)
  return reasons.length ? { level: 'degraded', reasons } : { level: 'ok', reasons: [] }
}

export const LEVEL_LOOK: Record<ConnLevel, { label: string; pill: 'ok' | 'degraded' | 'down' | 'neutral' }> = {
  ok: { label: 'Healthy', pill: 'ok' },
  degraded: { label: 'Degraded', pill: 'degraded' },
  down: { label: 'Down', pill: 'down' },
  paused: { label: 'Paused', pill: 'neutral' },
}

/** Sort: what needs an operator first. */
export const LEVEL_RANK: Record<ConnLevel, number> = { down: 0, degraded: 1, paused: 2, ok: 3 }

export const STATUS_LABEL: Record<string, string> = { active: 'Active', paused: 'Paused', error: 'Error', disconnected: 'Disconnected' }

// ───────────────────────────── platform summaries ─────────────────────────────

export interface PlatformSummary {
  platform: string
  connections: number
  tenants: number
  active: number
  paused: number
  killed: number
  errored: number
  degraded: number
  rateLimited: number
  deadWebhooks: number
  openAlerts: number
  /** The slowest connection's lag (seconds since its last successful sync). */
  maxLagSeconds: number | null
  lagging: number
  runs24h: number
  failed24h: number
}

export function emptySummary(platform: string): PlatformSummary {
  return { platform, connections: 0, tenants: 0, active: 0, paused: 0, killed: 0, errored: 0, degraded: 0, rateLimited: 0, deadWebhooks: 0, openAlerts: 0, maxLagSeconds: null, lagging: 0, runs24h: 0, failed24h: 0 }
}

/** Per platform: how many connections, in which state, and the error and lag picture across tenants. */
export function summarizePlatforms(rows: readonly ConnectionRow[], opts: { now: number; lagLimit: number; disabled?: readonly string[] }): Map<string, PlatformSummary> {
  const out = new Map<string, PlatformSummary>()
  const tenants = new Map<string, Set<string>>()
  for (const r of rows) {
    const s = out.get(r.platform) ?? emptySummary(r.platform)
    out.set(r.platform, s)
    const set = tenants.get(r.platform) ?? new Set<string>()
    tenants.set(r.platform, set)
    set.add(r.tenant_id)
    s.connections++
    if (r.status === 'active') s.active++
    if (r.status === 'paused') s.paused++
    if (r.status === 'error') s.errored++
    if (r.ops_killed) s.killed++
    if (r.rate_limited_until && Date.parse(r.rate_limited_until) > opts.now) s.rateLimited++
    s.deadWebhooks += r.dead_webhooks
    s.openAlerts += r.open_alerts
    s.runs24h += r.runs_24h
    s.failed24h += r.failed_24h
    if (r.lag_seconds !== null) {
      s.maxLagSeconds = Math.max(s.maxLagSeconds ?? 0, r.lag_seconds)
      if (r.status === 'active' && !r.ops_killed && r.lag_seconds > opts.lagLimit) s.lagging++
    }
    if (connectionVerdict(r, { now: opts.now, lagLimit: opts.lagLimit, platformOff: opts.disabled?.includes(r.platform) }).level === 'degraded') s.degraded++
  }
  for (const [p, set] of tenants) {
    const s = out.get(p)
    if (s) s.tenants = set.size
  }
  return out
}

// ───────────────────────────── filters ─────────────────────────────

export interface ConnectionFilter {
  tenant?: string | null
  platform?: string | null
  status?: string | null
  level?: ConnLevel | null
  /** Free text over the tenant's name / slug, the platform and the connection id. */
  q?: string | null
}

export interface VerdictedRow {
  row: ConnectionRow
  verdict: ConnVerdict
}

/**
 * Filter and sort: what needs an operator first; disconnected connections (only the one-workspace read lists them) last,
 * since nothing can be fixed there any more.
 */
export function filterConnections<R extends VerdictedRow>(rows: readonly R[], f: ConnectionFilter, tenantText: (id: string) => string): R[] {
  const q = (f.q ?? '').trim().toLowerCase()
  const gone = (r: R) => Number(r.row.status === 'disconnected')
  return rows
    .filter(({ row, verdict }) => {
      if (f.tenant && row.tenant_id !== f.tenant) return false
      if (f.platform && row.platform !== f.platform) return false
      if (f.status === 'killed' ? !row.ops_killed : f.status && row.status !== f.status) return false
      if (f.level && verdict.level !== f.level) return false
      if (q) {
        const hay = `${tenantText(row.tenant_id)} ${row.platform} ${platformLook(row.platform).short} ${row.connection_id}`.toLowerCase()
        if (!hay.includes(q)) return false
      }
      return true
    })
    .sort((a, b) => gone(a) - gone(b) || LEVEL_RANK[a.verdict.level] - LEVEL_RANK[b.verdict.level] || (b.row.lag_seconds ?? -1) - (a.row.lag_seconds ?? -1))
}

// ───────────────────────────── jobs: runs, dead letters, webhook inbox ─────────────────────────────

export const JOB_LABEL: Record<string, string> = {
  'connect.pull_orders': 'Pull orders',
  'connect.pull_payouts': 'Pull payouts',
  'connect.pull_catalog': 'Read listings',
  'connect.push_catalog': 'Publish products',
  'connect.push_inventory': 'Push stock',
  'connect.push_fulfillment': 'Send tracking',
  'connect.refresh_token': 'Renew access token',
  'connect.ensure_webhooks': 'Register webhooks',
  'connect.process_webhook': 'Process webhook',
  'connect.retry_imports': 'Retry failed imports',
  'connect.ready_to_ship': 'Ready to ship',
  'connect.privacy_request': 'Privacy request',
  'connect.place_sourcing_order': 'Place supplier order',
  'connect.track_sourcing_order': 'Track supplier order',
  'connect.deliver_webhook': 'Deliver outbound webhook',
  'connect.generate_listings': 'Write listings (AI)',
}

export function jobLabel(kind: string): string {
  return JOB_LABEL[kind] ?? kind.replace(/^[a-z]+\./, '').replace(/_/g, ' ')
}

function payloadOf(j: Job): Obj {
  return isObj(j.payload) ? j.payload : {}
}

/** Why a job ran: schedule, event, manual (the owner's "Sync now"), ops, webhook… */
export function jobTrigger(j: Job): string | null {
  return optStr(payloadOf(j).trigger)
}

export const TRIGGER_LABEL: Record<string, string> = { schedule: 'Scheduled', event: 'Stock or order change', manual: 'Owner’s Sync now', ops: 'Operations', webhook: 'Webhook' }

// ───────────────────────────── open platform ─────────────────────────────

export const SCOPE_LABEL: Record<string, string> = {
  read: 'REST read',
  write: 'REST write',
  'webhooks:manage': 'Webhooks',
  'mcp:read': 'MCP read',
  'mcp:write': 'MCP write',
}

/** One audited MCP write-tool call (reads are counted in the health, not logged): an audit trail, read as such. */
export interface McpCall {
  id: string
  tenant_id: string | null
  at: string
  tool: string
  outcome: string
  error_code: string | null
  api_key_id: string | null
}

export function mcpCallsFromAudit(entries: readonly AuditEntry[]): McpCall[] {
  return entries
    .filter((e) => e.action === 'connect.mcp.tool_called')
    .map((e) => {
      const a = isObj(e.after) ? e.after : {}
      return { id: e.id, tenant_id: e.tenant_id, at: e.at, tool: str(a.tool, e.resource_id), outcome: str(a.outcome), error_code: optStr(a.error_code), api_key_id: optStr(a.api_key_id) }
    })
    .sort((a, b) => Date.parse(b.at) - Date.parse(a.at))
}

// ───────────────────────────── Meta (closer) ─────────────────────────────

export interface MetaWorkspaceHealth {
  tenant_id: string
  assets: number
  invalid_tokens: number
  tokens_expiring_7d: number
  subscription_problems: number
  registration_pending: number
  registration_overdue: number
  capi_failed_24h: number
  capi_sent_24h: number
}

export interface MetaHealth {
  status: string
  mode: string
  graphVersion: string | null
  counts: { invalid_tokens: number; subscription_problems: number; registration_overdue: number; capi_failed_24h: number }
  workspaces: MetaWorkspaceHealth[]
  /** closer capped the list (500 workspaces, closer.meta_health): a workspace missing from it is unread there (BUG-1028) */
  truncated: boolean
  present: boolean
  /** why the counters could not be read: closer's query failed (`meta_connect.error`) or the whole health check did
   *  ('health check timed out'); null when read (N-08 review: an unread list is not "none connected") */
  error: string | null
}

export function parseMetaHealth(health: { status?: string; details?: unknown } | null | undefined): MetaHealth {
  const d = isObj(health?.details) ? health.details : {}
  const mc = isObj(d.meta_connect) ? d.meta_connect : null
  const c = mc && isObj(mc.counts) ? mc.counts : {}
  return {
    status: str(health?.status, 'unknown'),
    mode: str(mc?.mode, str(d.integrations_mode, 'unknown')),
    graphVersion: optStr(mc?.graph_version),
    counts: { invalid_tokens: num(c.invalid_tokens), subscription_problems: num(c.subscription_problems), registration_overdue: num(c.registration_overdue), capi_failed_24h: num(c.capi_failed_24h) },
    workspaces: objArr(mc?.workspaces).map((o) => ({
      tenant_id: str(o.tenant_id),
      assets: num(o.assets),
      invalid_tokens: num(o.invalid_tokens),
      tokens_expiring_7d: num(o.tokens_expiring_7d),
      subscription_problems: num(o.subscription_problems),
      registration_pending: num(o.registration_pending),
      registration_overdue: num(o.registration_overdue),
      capi_failed_24h: num(o.capi_failed_24h),
      capi_sent_24h: num(o.capi_sent_24h),
    })),
    truncated: mc?.truncated === true,
    present: mc !== null,
    error: healthError(d, mc),
  }
}

/** The error of one health detail (`{error}` when closer's query failed) or, when the detail is missing, of the whole
 *  health check (ops answers `{error: 'health check timed out'}` in place of the details). */
function healthError(details: Obj, detail: Obj | null): string | null {
  return detail ? optStr(detail.error) : optStr(details.error)
}

/** Needs attention: the same conditions that make closer degraded, plus tokens about to expire and failed CAPI events. */
export function metaWorkspaceProblems(w: MetaWorkspaceHealth): string[] {
  const out: string[] = []
  if (w.invalid_tokens) out.push(`${w.invalid_tokens} invalid ${w.invalid_tokens === 1 ? 'token' : 'tokens'}: the owner must reconnect`)
  if (w.subscription_problems) out.push(`${w.subscription_problems} webhook ${w.subscription_problems === 1 ? 'subscription' : 'subscriptions'} broken`)
  if (w.registration_overdue) out.push(`${w.registration_overdue} WhatsApp ${w.registration_overdue === 1 ? 'registration' : 'registrations'} overdue`)
  if (w.tokens_expiring_7d) out.push(`${w.tokens_expiring_7d} ${w.tokens_expiring_7d === 1 ? 'token expires' : 'tokens expire'} within 7 days`)
  if (w.capi_failed_24h) out.push(`${w.capi_failed_24h} Conversions API ${w.capi_failed_24h === 1 ? 'event' : 'events'} failed (24 h)`)
  return out
}

export const META_CHANNEL_LABEL: Record<string, string> = { messenger: 'Facebook Page', instagram: 'Instagram', whatsapp: 'WhatsApp number' }

/**
 * The inbox channels a workspace has connected (closer's health `details.channels`, from closer.channel_accounts): every
 * channel the console inbox lists, one-click or not. `meta_connect` counts only the one-click assets, so a channel
 * connected with a pasted token, by the demo seed or in the simulator shows here and not there (N-08).
 */
export interface ChannelWorkspaceHealth {
  tenant_id: string
  messenger: number
  instagram: number
  whatsapp: number
  needs_attention: number
}

export interface ChannelHealth {
  workspaces: ChannelWorkspaceHealth[]
  /** closer capped the list (1,500 workspace × channel rows, closer.channel_health) and left out the workspaces past
   *  the cap: one missing from it is unread there, never "none connected" (BUG-1028) */
  truncated: boolean
  /** closer reported the list (false: an owletly-core older than closer migration 0011, or a health check that failed) */
  present: boolean
  /** why the list could not be read (closer's query failed, or the whole health check did); null when read */
  error: string | null
}

export function parseChannelHealth(health: { details?: unknown } | null | undefined): ChannelHealth {
  const d = isObj(health?.details) ? health.details : {}
  const ch = isObj(d.channels) ? d.channels : null
  return {
    workspaces: objArr(ch?.workspaces).map((o) => ({
      tenant_id: str(o.tenant_id),
      messenger: num(o.messenger),
      instagram: num(o.instagram),
      whatsapp: num(o.whatsapp),
      needs_attention: num(o.needs_attention),
    })),
    truncated: ch?.truncated === true,
    present: ch !== null,
    error: healthError(d, ch),
  }
}

/** Whether a health list was read: present and without an error. Only then may ops say "none connected" (N-08 review). */
export const healthRead = (h: { present: boolean; error: string | null }) => h.present && h.error === null

/** Why a health list is not there, for "could not be read: …" (the error, or the list missing from an older core). */
export const healthUnreadReason = (h: { present: boolean; error: string | null }) => h.error ?? (h.present ? '' : 'this owletly-core does not report it')

type HealthList = { present: boolean; error: string | null; truncated: boolean; workspaces: readonly { tenant_id: string }[] }

/**
 * Whether a health list speaks for one workspace: read, and either complete or listing it. closer caps both lists and
 * says `truncated` when it hit the cap; a workspace past the cap is unread there, never "none connected" (BUG-1028).
 */
export const healthReadFor = (h: HealthList, tenantId: string) => healthRead(h) && (!h.truncated || h.workspaces.some((w) => w.tenant_id === tenantId))

/** Why a health list does not speak for one workspace, for "could not be read: …" (healthUnreadReason, or the cap). */
export const healthUnreadReasonFor = (h: HealthList, tenantId: string) =>
  healthReadFor(h, tenantId) ? '' : healthRead(h) ? 'closer’s list is capped and stops before this workspace' : healthUnreadReason(h)

const META_CHANNEL_PLURAL: Record<string, string> = { messenger: 'Facebook Pages', instagram: 'Instagram accounts', whatsapp: 'WhatsApp numbers' }

/** "Facebook Page, Instagram and 2 WhatsApp numbers": the connected channels of a workspace in words ('' when none). */
export function channelSummary(w: ChannelWorkspaceHealth): string {
  const parts = (['messenger', 'instagram', 'whatsapp'] as const)
    .filter((ch) => w[ch] > 0)
    .map((ch) => (w[ch] === 1 ? META_CHANNEL_LABEL[ch] : `${w[ch]} ${META_CHANNEL_PLURAL[ch]}`))
  return parts.length > 1 ? `${parts.slice(0, -1).join(', ')} and ${parts[parts.length - 1]}` : (parts[0] ?? '')
}

/** A row of ops' Meta workspaces table: the one-click counters (zero when the workspace has none) with its inbox channels. */
export interface MetaWorkspaceRow extends MetaWorkspaceHealth {
  channels: ChannelWorkspaceHealth | null
}

/**
 * Every workspace with a connected Meta inbox channel or a one-click asset: closer's two health lists joined by
 * workspace. A workspace whose channels were seeded, pasted or simulated has no one-click row and is listed too (N-08).
 */
export function metaWorkspaceRows(meta: readonly MetaWorkspaceHealth[], channels: readonly ChannelWorkspaceHealth[]): MetaWorkspaceRow[] {
  const chOf = new Map(channels.map((c) => [c.tenant_id, c]))
  const rows: MetaWorkspaceRow[] = meta.map((m) => ({ ...m, channels: chOf.get(m.tenant_id) ?? null }))
  const seen = new Set(meta.map((m) => m.tenant_id))
  for (const c of channels) {
    if (seen.has(c.tenant_id)) continue
    rows.push({ tenant_id: c.tenant_id, assets: 0, invalid_tokens: 0, tokens_expiring_7d: 0, subscription_problems: 0, registration_pending: 0, registration_overdue: 0, capi_failed_24h: 0, capi_sent_24h: 0, channels: c })
  }
  return rows
}

/** What needs attention in a row: the one-click problems and the inbox channels in `needs_attention`. */
export function metaRowProblems(w: MetaWorkspaceRow): string[] {
  const out = metaWorkspaceProblems(w)
  const n = w.channels?.needs_attention ?? 0
  if (n) out.push(`${n} ${n === 1 ? 'channel needs' : 'channels need'} attention in the inbox settings`)
  return out
}

/** The public status page of a confirmation code (served by owletly-core; Meta shows it to the person). */
export const dataDeletionStatusPath = (code: string) => `/public/v1/closer/meta/data-deletion/${encodeURIComponent(code)}`

// ───────────────────────────── app credentials form ─────────────────────────────

export const SECRET_ENV_RE = /^OWLETLY_CONNECT_[A-Z0-9_]{1,80}$/
export const EXTRA_KEY_RE = /^[a-z][a-z0-9_]{0,40}$/

export interface ExtraSpec {
  key: string
  label: string
  help?: string
  /** Sealed: named by an environment variable, never typed here. */
  secret?: boolean
}

/** The platform extras the adapters read (connect.md §7, meta.md §12 step 3, runbooks/connect.md §10). */
export const PLATFORM_EXTRAS: Partial<Record<PlatformKey, ExtraSpec[]>> = {
  meta_catalog: [
    { key: 'config_id', label: 'Facebook Login for Business configuration id', help: 'Configuration (a): Pages + Instagram + catalog permissions.' },
    { key: 'whatsapp_config_id', label: 'WhatsApp Embedded Signup configuration id', help: 'Configuration (b): Embedded Signup v4.' },
    { key: 'verify_token', label: 'Webhook verify token', help: 'Used for Meta’s webhook handshake.', secret: true },
  ],
  amazon: [
    { key: 'application_id', label: 'SP-API application id', help: 'From the Solution Provider Portal.' },
    { key: 'version', label: 'Authorization version', help: '“beta” while the app is a draft; empty once published.' },
    { key: 'pii_role', label: 'Restricted buyer data role', help: '“true” only after Amazon granted the role (gate F-3).' },
  ],
  google_merchant: [{ key: 'token_url', label: 'OAuth token URL override', help: 'Leave empty for Google’s own.' }],
}

export function suggestedSecretEnv(platform: string, what: string): string {
  const p = platform === 'meta_catalog' ? 'META' : platform === 'google_merchant' ? 'GOOGLE' : platform.toUpperCase()
  if (platform === 'meta_catalog' && what === 'CLIENT_SECRET') return 'OWLETLY_CONNECT_META_APP_SECRET'
  return `OWLETLY_CONNECT_${p}_${what}`
}

export interface CredentialForm {
  platform: string
  client_id: string
  client_secret_env: string
  webhook_secret_env: string
  api_version: string
  /**
   * Public extras. The read API masks stored values too, so a stored extra is never pre-filled: empty keeps it, a new
   * value replaces it and `remove` deletes it.
   */
  extras: { key: string; value: string; stored?: boolean; remove?: boolean }[]
  secret_extras: { key: string; env: string }[]
}

/** Field → message for what the action would refuse (the server checks again; this saves a round trip). */
export function validateCredentialForm(f: CredentialForm): Record<string, string> {
  const err: Record<string, string> = {}
  if (!f.client_id.trim()) err.client_id = 'Required.'
  else if (f.client_id.trim().length > 300) err.client_id = 'At most 300 characters.'
  for (const field of ['client_secret_env', 'webhook_secret_env'] as const) {
    const v = f[field].trim()
    if (v && !SECRET_ENV_RE.test(v)) err[field] = 'The name of an environment variable starting with OWLETLY_CONNECT_ (capitals, digits and _).'
  }
  if (f.api_version.trim().length > 40) err.api_version = 'At most 40 characters.'
  f.extras.forEach((x, i) => {
    if (x.key && !EXTRA_KEY_RE.test(x.key)) err[`extras.${i}`] = 'Names are snake_case.'
    else if (x.value.length > 500) err[`extras.${i}`] = 'At most 500 characters.'
  })
  f.secret_extras.forEach((x, i) => {
    if (!x.env.trim()) return
    if (!EXTRA_KEY_RE.test(x.key)) err[`secret_extras.${i}`] = 'Names are snake_case.'
    else if (!SECRET_ENV_RE.test(x.env.trim())) err[`secret_extras.${i}`] = 'An OWLETLY_CONNECT_* variable name.'
  })
  return err
}

/**
 * The action input. Blank secret variables are left out (the stored secret is kept). Extras are merged into the stored
 * ones by the action: a blank one is left out (kept), a removed one is sent as "" (the action deletes it). The API
 * version is always sent as it stands: saving replaces the override, and blank means the adapter's pinned version.
 */
export function credentialInput(f: CredentialForm): Record<string, unknown> {
  const input: Record<string, unknown> = { platform: f.platform, client_id: f.client_id.trim() }
  if (f.client_secret_env.trim()) input.client_secret_env = f.client_secret_env.trim()
  if (f.webhook_secret_env.trim()) input.webhook_secret_env = f.webhook_secret_env.trim()
  if (f.api_version.trim()) input.api_version = f.api_version.trim()
  const extra: Record<string, string> = {}
  for (const x of f.extras) {
    const k = x.key.trim()
    if (!k) continue
    if (x.remove) {
      if (x.stored) extra[k] = ''
      continue
    }
    const v = x.value.trim()
    if (v) extra[k] = v
  }
  if (Object.keys(extra).length) input.extra = extra
  const sec: Record<string, string> = {}
  for (const x of f.secret_extras) if (x.key.trim() && x.env.trim()) sec[x.key.trim()] = x.env.trim()
  if (Object.keys(sec).length) input.extra_secret_env = sec
  return input
}

// ───────────────────────────── rewrap ─────────────────────────────

export interface RewrapModule {
  module: string
  installed: boolean
  rewrapped: number | null
  error: string | null
}

export interface RewrapResult {
  rewrapped: number
  key_id: string | null
  modules: RewrapModule[]
}

export function parseRewrap(result: unknown): RewrapResult | null {
  if (!isObj(result)) return null
  return {
    rewrapped: num(result.rewrapped),
    key_id: optStr(result.key_id),
    modules: objArr(result.modules).map((m) => ({ module: str(m.module), installed: bool(m.installed), rewrapped: optNum(m.rewrapped), error: optStr(m.error) })),
  }
}

/** A clean run: every installed module answered without an error (then the old vault key may be dropped). */
export function rewrapClean(r: RewrapResult): boolean {
  return r.modules.every((m) => !m.error)
}

// ───────────────────────────── webhook replay ─────────────────────────────

/**
 * What connect.replay_webhook answered (`{webhook, outcome, note}`, run 4): the inbox row after it processed the webhook
 * again, `outcome` = that row's state and `note` = why it was ignored or what went wrong ("order not imported: …").
 */
export interface ReplayedWebhook {
  id: string
  status: string
  error: string | null
  note: string | null
  topic: string | null
  platform: string | null
  connection_id: string | null
  object_id: string | null
  event_id: string | null
  processed_at: string | null
}

export function parseReplay(result: unknown): ReplayedWebhook | null {
  const r = isObj(result) ? result : null
  const w = r && isObj(r.webhook) ? r.webhook : null
  if (!r || !w) return null
  return {
    id: str(w.id),
    status: str(r.outcome) || str(w.status),
    error: optStr(w.error),
    note: optStr(r.note) ?? optStr(w.error),
    topic: optStr(w.topic),
    platform: optStr(w.platform),
    connection_id: optStr(w.connection_id),
    object_id: optStr(w.object_id),
    event_id: optStr(w.event_id),
    processed_at: optStr(w.processed_at),
  }
}

/** What a replay did, in one sentence and a tone (inbox states: received, processed, ignored, failed, dead). */
export function replaySentence(w: ReplayedWebhook): { tone: 'ok' | 'degraded' | 'down'; text: string } {
  const what = w.topic ? `the ${w.topic} webhook` : 'the webhook'
  const note = w.note
  switch (w.status) {
    case 'processed':
      return note
        ? { tone: 'degraded', text: `Replayed and processed, but ${note.replace(/\.$/, '')}. Fix the cause (a link, a product), then replay again.` }
        : { tone: 'ok', text: `Replayed: ${what} was pulled from the platform again and processed.` }
    case 'ignored':
      return {
        tone: 'degraded',
        text: `Replayed, then ignored${note ? `: ${note}` : ''}.${note === 'connection not syncing' ? ' Its connection is paused, stopped or disconnected; resume it first if the update still matters.' : ''}`,
      }
    case 'received':
      return { tone: 'ok', text: `Replayed: ${what} is queued for processing.` }
    default:
      return { tone: 'down', text: `Replay ${w.status || 'failed'}${note ? `: ${note}` : ''}. Fix the cause and replay again.` }
  }
}
