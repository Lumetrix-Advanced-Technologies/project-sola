/**
 * ops — the manifest-driven control plane at /ops/v1 (contract §11, ADR-0014; platform admins only).
 *
 * Reconciled with services/core/internal/modules/ops (owner: ops team). Shapes mirror the Go JSON tags;
 * function names are stable — apps call these, not raw paths. Every secret setting comes back masked
 * ("••••••••" or "••••••••1234"); sending a masked value back unchanged keeps the stored secret.
 * Errors are problem+json (`ProblemError`): settings that violate the schema → 422 `settings_invalid` with
 * per-field `errors`; dangerous actions without `confirm: true` → 422 `confirmation_required`; protected
 * modules (identity, ops) → 422 `kill_switch_forbidden` / `module_protected`; KB path tricks → 400
 * `kb_path_invalid` (or 404 for links escaping OWLETLY_KB_DIR); kill-switch / enablement policy unreadable → 503
 * `settings_unavailable`. Password-like secrets (password, passphrase, PIN, private key) never show a tail.
 * Reads of one tenant's data (tenant detail, tenant settings layer, tenant-filtered events / jobs / audit, a
 * tenant job's detail, tenant integrations) are audited; pass `reason` (e.g. "INC-0007") to explain them.
 */
import type { RequestOptions, OwletlyClient } from '../client'
import type { ID, List, Page, Timestamp } from '../types'
import type { PosDay } from './pos'
import type { CalibrationView } from './shield'
import type { ActionResult, ActionRun, ActionSpec, AuditEntry, ConsumerInfo, ContingencyPanel, CreateIncidentInput, CreateTenantInput, CreatedTenant, DeadLetter, EventRecord, FXRateUsed, FlagOverride, FlagState, Incident, IncidentSeverity, IncidentStatus, IntegrationsView, Job, JobKind, JobKindStats, JobStats, KbDocument, KbEntry, KbHit, KillSwitch, KillSwitchInput, MRRRow, MaintenanceInput, MaintenanceView, MaskedSecret, MetricsSummary, Migration, ModuleEventStats, ModuleMetrics, ModuleSummary, NetworkCalibration, OpsConnectConnectionRow, OpsTenant, OutboxError, Overview, PatchIncidentInput, PlatformCredentialsView, PutFlagInput, ReleaseResult, ReplayInput, ReplayResult, ResolveIncidentInput, RevenueFigures, RevenueReconciliation, RevenueTaxRow, RunActionInput, SetModuleResult, SettingsView, SystemStatus, TaxSummary, TenantInvoice, TenantModule, TenantUsage, TimelineInput, TrainingExport, TrainingManifest, UpdateTenantInput } from '../generated/ops.generated'
export type * from '../generated/ops.generated'

type Opts = Omit<RequestOptions, 'body' | 'query'>
export type HealthStatus = 'ok' | 'degraded' | 'down'

/** Minimal JSON Schema object as sent by the API (rendered by @owletly/ui SchemaForm). */
export type JsonSchema = Record<string, unknown>

export type KillSwitchScope = 'global' | 'tenant'

export interface ActionView extends ActionSpec {
  runnable: boolean
  last_run: ActionRun | null
}

export interface ModuleDetail extends ModuleSummary {
  migrations?: Migration[]
  job_kinds?: JobKind[]
  flags?: FlagState[]
  actions?: ActionView[]
  event_stats?: ModuleEventStats
  /** job status → count for kinds "<module>.*" */
  jobs?: Record<string, number>
}

/** An order link as ops sees it (never buyer data); the connect module's OrderLink. */
export interface OpsConnectOrderLink {
  id: ID
  connection_id: ID
  external_order_id: string
  external_number?: string
  order_id?: ID
  state: 'imported' | 'failed' | 'skipped'
  import_error?: string
  attempts: number
  skip_reason?: string
  dismissed_by?: string
  dismissed_reason?: string
  dismissed_at?: Timestamp
  fulfillment_due_at?: Timestamp
  fulfillment_error?: string
  rts_pending?: boolean
  rts_requested_at?: Timestamp
  rts_error?: string
  /** The channel's latest status could not be applied yet (why; retried by the next poll). Declared 2026-12-05. */
  status_sync_error?: string
  /** What the channel took off the order after import (cancelled items, partial refunds). Declared 2026-12-05. */
  reduced_minor?: number
  created_at: Timestamp
  last_synced_at: Timestamp
  [key: string]: unknown
}

export interface PutSettingsInput {
  /** PUT: full override document for the layer; PATCH: merged into it (null removes a key). Audited. */
  values: Record<string, unknown>
  tenant_id?: ID | null
  reason?: string
  /** Optimistic concurrency: the layer's version you edited (409 settings_version_conflict if stale). */
  expected_version?: number
}

export interface FlagDetail extends FlagState {
  overrides: FlagOverride[]
}

/**
 * What connect's and closer's Meta ops actions answer in `ActionResult.result` (server: connect `ops.go`, closer
 * `meta_ops.go`), so pages read them typed instead of casting `unknown` (2026-12-05). Read with `actionResultOf`.
 */
export interface ConnectActionResults {
  'connect.resync_connection': { queued: string[] }
  'connect.replay_webhook': { webhook: Record<string, unknown>; outcome: string; note?: string }
  'connect.rebuild_inventory_push': { connections: ID[] | null }
  'connect.disconnect_connection': { connection_id: ID; status: string }
  'connect.dismiss_import': { order_link: Record<string, unknown> }
  'connect.resolve_privacy_review': { connection_id: ID; status: string; decision: 'disconnect' | 'keep' }
  'connect.kill_connection': { connection_id: ID; ops_killed: boolean }
  'connect.ensure_webhooks': { connection_id: ID; webhooks_url?: string; webhooks_error?: string; skipped?: string }
  /** The public extras and api_version override stored for a platform's app (D-1676: the app itself is in the server environment). */
  'connect.set_app_extras': {
    platform: string
    api_version: string
    extra: Record<string, string>
  }
  'connect.rewrap_secrets': {
    rewrapped: number
    key_id: string
    /** Other modules' sealed secrets (closer's Meta tokens, merchants' payment credentials). */
    modules: { module: string; installed: boolean; rewrapped?: number; error?: string }[]
  }
  /** closer's Meta actions answer the workspace's Meta status; `warnings` says what did not work. */
  'closer.meta_resubscribe': { warnings?: string[] } & Record<string, unknown>
  'closer.meta_refresh_tokens': { warnings?: string[] } & Record<string, unknown>
  'closer.meta_disconnect': { warnings?: string[] } & Record<string, unknown>
}

/** The typed result of one of `ConnectActionResults`' actions (undefined when the action answered nothing). */
export function actionResultOf<K extends keyof ConnectActionResults>(_key: K, res: Pick<ActionResult, 'result'>): ConnectActionResults[K] | undefined {
  const r = res.result
  return r && typeof r === 'object' ? (r as ConnectActionResults[K]) : undefined
}

// ───────────────────────────── tenants ─────────────────────────────

export type TenantStatus = 'active' | 'suspended' | 'archived'

/** A row of GET /ops/v1/tenants. */
export interface TenantRow extends OpsTenant {
  disabled_modules: number
  /** engaged tenant-scoped kill switches */
  kill_switches: number
}

export interface TenantDetail extends OpsTenant {
  modules: Record<string, boolean>
  module_states: TenantModule[]
  /** tenant-scoped switches (global ones show in module_states[].killed) */
  kill_switches: KillSwitch[]
  usage: TenantUsage
}

// ───────────────────────────── jobs, outbox, events ─────────────────────────────

export type JobStatus = 'pending' | 'running' | 'done' | 'failed' | 'dead'

export interface ModuleJobs extends Page<Job> {
  stats: JobKindStats[]
  kinds: JobKind[]
}

export interface OutboxStatus {
  mode: 'nats' | 'inprocess' | (string & {})
  pending: number
  /** = failed: pending rows that failed at least once */
  retrying: number
  failed: number
  oldest_pending_seconds: number
  lag_seconds: number
  oldest_pending_at: Timestamp | null
  published_last_hour: number
  dead_letters: number
  last_errors: OutboxError[]
  failures: OutboxError[]
  dead_letter_list: DeadLetter[]
  consumers: ConsumerInfo[]
}

// ───────────────────────────── audit, incidents, kb, system ─────────────────────────────

export type AuditActorType = 'user' | 'api_key' | 'agent' | 'system' | 'platform_admin'

/** Every actor type, for the audit page's filter. */
export const AUDIT_ACTOR_TYPES: readonly AuditActorType[] = ['user', 'api_key', 'agent', 'system', 'platform_admin']

/** GET /ops/v1/tenants/{id}/billing. */
export interface TenantBilling {
  tenant_id: ID
  subscription: {
    plan: string
    status: string
    rail: string
    collection: string
    currency: string
    amount: { minor: number; currency: string }
    interval: string
    current_period_end?: Timestamp
    trial_end?: Timestamp
    cancel_at_period_end: boolean
    past_due_since?: Timestamp
    legal_issuer: string
    /**
     * A card subscription checkout billing opened is remembered and no card subscription was adopted from it yet (a
     * Bangladeshi workspace still on its wallet rail with a card contingency checkout, or a card-rail workspace without
     * a card subscription): `billing.sync_from_stripe` adopts it if it was paid and every webhook was lost (BUG-0572).
     * Added 2026-12-19 (BUG-0991); older servers omit it.
     */
    checkout_pending?: boolean
  }
  entitlements: { plan: string; status: string; modules: string[]; limits: Record<string, number> }
  in_good_standing: boolean
  /**
   * The workspace's latest 25 invoices from billing, newest first, with the ids billing's invoice actions take
   * (BUG-0453, 2026-12-12). null when billing cannot list them: fold billing's invoice events instead (about 7 days).
   */
  invoices?: TenantInvoice[] | null
  /** Older invoices exist beyond `invoices`. */
  invoices_more?: boolean
}

// ── Owletly's own revenue and the tax on it (permission ops.billing.read; contracts.Billing) ────────────────────────

/**
 * @deprecated 2026-12-02: report rows' `holder` is now the holder ENTITY (`RevenueHolder`) and the account is in
 * `account`. Kept so existing code compiles; the server still reads a `holder` filter given as any settlement
 * account id (`bkash` | `nagad` | `stripe`, `contracts.HolderOfAccount`) as the `account` filter.
 */
export type HolderAccount = SettlementAccount

/**
 * Settlement accounts Owletly's own subscription money lands in (founders, 2026-12-02): bKash, Nagad (the Bangladesh
 * rail) and Stripe (the international rail), every one held by Lumetrix (ADR-0028).
 */
export type SettlementAccount = 'bkash' | 'nagad' | 'stripe'
/**
 * The holder entity: Lumetrix, Owletly's sole owner, seller of record and invoice issuer in every market (ADR-0028,
 * D-1675). A second holder (bKash + Nagad) existed until 2026-12-22; servers since then answer any other `?holder`
 * with 400 `validation_failed`.
 */
export type RevenueHolder = 'lumetrix'
/**
 * A report row's `holder` as typed: a `RevenueHolder` from 2026-12-02 servers; an account id (`HolderAccount`) from
 * older ones. Narrow with `isRevenueHolder`.
 */
export type ReportHolder = RevenueHolder | HolderAccount
export function isRevenueHolder(h: string): h is RevenueHolder {
  return h === 'lumetrix'
}
/** The accounts of the holder (fixed display order). */
export const HOLDER_ACCOUNTS: Record<RevenueHolder, SettlementAccount[]> = { lumetrix: ['bkash', 'nagad', 'stripe'] }
/** The settlement accounts of each rail (the rail is the tax-and-numbering profile, ADR-0028): bKash and Nagad settle the Bangladesh rail, Stripe the international one. */
export const RAIL_ACCOUNTS: Record<'bkash' | 'stripe', SettlementAccount[]> = { bkash: ['bkash', 'nagad'], stripe: ['stripe'] }

/**
 * Period: `from` / `to` as YYYY-MM-DD (each rail's own days) or RFC 3339; `to` exclusive. Default: the current calendar
 * month (the month of now in UTC), as dates.
 */
export interface RevenueParams {
  /**
   * YYYY-MM-DD: calendar days in each rail's filing time zone (Bangladesh rail: Asia/Dhaka, international rail:
   * Australia; the zone its months are counted in, BUG-0548, ADR-0028); an RFC 3339 time: the same instant on every
   * rail. `to` is exclusive.
   */
  from?: string
  to?: string
  /** Currency of the converted total (default: billing setting reporting.currency, USD). */
  reporting_currency?: string
  /** The holder: `lumetrix` or nothing (any other id is a 400 since ADR-0028). A legacy account id here is read as `account`. */
  holder?: RevenueHolder | HolderAccount
  /** One settlement account (bkash | nagad | stripe); holder-level MRR then covers the account's rail. */
  account?: SettlementAccount
  currency?: string
}

/**
 * A detail row (account × currency × plan × month), an account row (`by_account`), a holder row (`by_holder`: the
 * sum of the accounts in one currency, `account` absent; one per currency since ADR-0028) or a currency row
 * (`by_currency`: `holder` "").
 */
export interface RevenueRow extends RevenueFigures {
  /** The holder ENTITY (since 2026-12-02; it was the account id before). */
  holder: ReportHolder | ''
  /** The holder's legal name (billing setting `issuer.legal_name`, ADR-0028); never shown to workspaces. */
  holder_entity: string
  holder_country: string
  /** Detail and account rows only. */
  account?: SettlementAccount
  /** "Nagad merchant account" */
  account_label?: string
  currency: string
  plan?: string
  /** YYYY-MM in the rail's filing time zone (ADR-0028). */
  month?: string
}

/** The converted total: a MANAGEMENT VIEW (holders are different legal entities). Never mixes currencies silently. */
export interface ReportingTotal extends RevenueFigures {
  currency: string
  label: string
  /** False when a currency had no FX rate (left out, listed in missing_currencies). */
  complete: boolean
  missing_currencies: string[]
  mrr_minor: number
  mrr_net_minor: number
  arr_minor: number
  arr_net_minor: number
  rates: FXRateUsed[]
  /**
   * The same converted figures per holder and per account. Every level is the sum of the account × currency
   * conversions: accounts add up to their holder, holders to the total, exactly. From 2026-12-02.
   */
  by_holder?: ConvertedRow[]
  by_account?: ConvertedRow[]
}

/** One holder (no `account`) or account in the reporting currency (management view). */
export interface ConvertedRow extends RevenueFigures {
  holder: RevenueHolder
  holder_entity: string
  account?: SettlementAccount
  account_label?: string
  /** False when one of its currencies had no FX rate (left out, listed in missing_currencies). */
  complete: boolean
  missing_currencies: string[]
  /** Holder rows only (0 on account rows). */
  mrr_minor: number
  mrr_net_minor: number
  arr_minor: number
  arr_net_minor: number
}

/** GET /ops/v1/billing/revenue. */
export interface RevenueReport {
  from: Timestamp
  to: Timestamp
  /** A calendar-date period (each holder's own days; `from` / `to` then carry the dates at 00:00 UTC). From 2026-12-12. */
  from_date?: string
  to_date?: string
  reporting_currency: string
  generated_at: Timestamp
  /** Settlement account × currency (bKash, Nagad and Stripe, every one Lumetrix's since ADR-0028). From 2026-12-02. */
  by_account?: RevenueRow[]
  /** Holder entity × currency: the sum of its accounts. */
  by_holder: RevenueRow[]
  by_currency: RevenueRow[]
  /** Account × currency × plan × month. */
  rows: RevenueRow[]
  tax_by_regime: RevenueTaxRow[]
  mrr: MRRRow[]
  total: ReportingTotal
  /** From 2026-12-02. */
  reconciliation?: RevenueReconciliation
  notes: string[]
}

export interface TaxSummaryParams {
  /** As RevenueParams: YYYY-MM-DD is a calendar day in each rail's filing time zone (BUG-0548, ADR-0028); RFC 3339 an instant. */
  from?: string
  to?: string
  /** The holder: `lumetrix` or nothing (any other id is a 400 since ADR-0028). A legacy account id here is read as `account`. */
  holder?: RevenueHolder | HolderAccount
  /** Regime country (BD, AU). */
  country?: string
}

export interface ContingencyTenant {
  tenant_id: ID
  name: string
  country: string
  bangladesh: boolean
  subscription?: TenantBilling['subscription']
  /** The workspace's Owletly subscription moved to the card rail (Stripe, Lumetrix). */
  on_card_rail: boolean
  /** Flow B providers with the readiness of the merchant's own credentials (SSLCommerz store, wallets). */
  payment_providers: Omit<OpsPaymentProvider, 'credentials' | 'credentials_configured'>[]
}

/** A payment provider of a tenant in GET /ops/v1/integrations?tenant_id= (ADR-0021 §10). */
export interface OpsPaymentProvider {
  name: string
  /** offered by the tenant's country pack */
  available: boolean
  enabled: boolean
  ready: boolean
  default: boolean
  mode: 'simulator' | 'test' | 'live' | (string & {})
  methods: string[]
  reason?: string
  /** The merchant's own credentials are stored (values never returned; masked below). */
  credentials_configured: boolean
  credentials: MaskedSecret[]
}

/** payments' ops actions for the provider override (tenant-scoped; a reason of 3 to 500 characters each). */
export const PAYMENT_OVERRIDE_ACTIONS = { set: 'payments.set_provider_override', clear: 'payments.clear_provider_override' } as const

export interface OpsMe {
  user_id: ID
  name: string
  email: string
  actor: { type: string; id: string; name: string }
  /** Listed in read_only_operators: only ops.*.read permissions. */
  read_only: boolean
  permissions: string[]
}

// Type literal (not interface) so intersections stay assignable to the client's Query index signature.
export type Paged = {
  limit?: number
  cursor?: string | null
}

/** Reason recorded with audited reads of one tenant's data (ops.tenant_data.viewed). */
export type ReadReason = { reason?: string }

const enc = encodeURIComponent
const m = (id: string) => `/ops/v1/modules/${enc(id)}`
const kbPath = (path: string) => path.split('/').filter(Boolean).map(enc).join('/')

export const ops = {
  me: (c: OwletlyClient, opts?: Opts) => c.get<OpsMe>('/ops/v1/me', opts),
  overview: (c: OwletlyClient, params?: { fresh?: boolean }, opts?: Opts) => c.get<Overview>('/ops/v1/overview', { ...opts, query: params }),

  // maintenance
  getMaintenance: (c: OwletlyClient, opts?: Opts) => c.get<MaintenanceView>('/ops/v1/maintenance', opts),
  setMaintenance: (c: OwletlyClient, input: MaintenanceInput, opts?: Opts) => c.put<MaintenanceView>('/ops/v1/maintenance', input, opts),

  // modules
  listModules: (c: OwletlyClient, opts?: Opts) => c.get<List<ModuleSummary>>('/ops/v1/modules', opts),
  getModule: (c: OwletlyClient, id: string, opts?: Opts) => c.get<ModuleDetail>(m(id), opts),
  moduleMetrics: (c: OwletlyClient, id: string, opts?: Opts) => c.get<ModuleMetrics>(`${m(id)}/metrics`, opts),
  moduleEvents: (
    c: OwletlyClient,
    id: string,
    params?: Paged & { kind?: 'published' | 'consumed'; type?: string; tenant_id?: ID; since?: Timestamp } & ReadReason,
    opts?: Opts,
  ) => c.page<EventRecord>(`${m(id)}/events`, params, opts),
  moduleJobs: (
    c: OwletlyClient,
    id: string,
    params?: Paged & { status?: JobStatus; kind?: string; tenant_id?: ID } & ReadReason,
    opts?: Opts,
  ) => c.get<ModuleJobs>(`${m(id)}/jobs`, { ...opts, query: params }),

  // settings
  getSettings: (c: OwletlyClient, id: string, tenantId?: ID | null, opts?: Opts & ReadReason) => {
    const { reason, ...rest } = opts ?? {}
    return c.get<SettingsView>(`${m(id)}/settings`, { ...rest, query: { tenant_id: tenantId ?? undefined, reason } })
  },
  putSettings: (c: OwletlyClient, id: string, input: PutSettingsInput, opts?: Opts) =>
    c.put<SettingsView>(
      `${m(id)}/settings`,
      { values: input.values, reason: input.reason, expected_version: input.expected_version },
      { ...opts, query: { tenant_id: input.tenant_id ?? undefined } },
    ),
  patchSettings: (c: OwletlyClient, id: string, input: PutSettingsInput, opts?: Opts) =>
    c.patch<SettingsView>(
      `${m(id)}/settings`,
      { values: input.values, reason: input.reason, expected_version: input.expected_version },
      { ...opts, query: { tenant_id: input.tenant_id ?? undefined } },
    ),
  resetSettings: (c: OwletlyClient, id: string, tenantId?: ID | null, reason?: string, opts?: Opts) =>
    c.delete<SettingsView>(`${m(id)}/settings`, { ...opts, query: { tenant_id: tenantId ?? undefined, reason } }),

  // actions
  listActions: (c: OwletlyClient, id: string, opts?: Opts) => c.get<List<ActionView>>(`${m(id)}/actions`, opts),
  runAction: (c: OwletlyClient, id: string, key: string, input: RunActionInput, opts?: Opts) =>
    c.post<ActionResult>(`${m(id)}/actions/${enc(key)}`, input, { idempotencyKey: true, ...opts }),

  // kill switches
  moduleKillSwitches: (c: OwletlyClient, id: string, opts?: Opts) => c.get<List<KillSwitch>>(`${m(id)}/kill-switch`, opts),
  listKillSwitches: (c: OwletlyClient, opts?: Opts) => c.get<List<KillSwitch>>('/ops/v1/kill-switches', opts),
  /** 201 when newly engaged, 200 when an engaged switch got a new reason. */
  engageKillSwitch: (c: OwletlyClient, id: string, input: KillSwitchInput, opts?: Opts) =>
    c.post<KillSwitch>(`${m(id)}/kill-switch`, input, { idempotencyKey: true, ...opts }),
  /** Idempotent: `released: false` when nothing was engaged at that scope. */
  releaseKillSwitch: (c: OwletlyClient, id: string, tenantId?: ID | null, reason?: string, opts?: Opts) =>
    c.delete<ReleaseResult>(`${m(id)}/kill-switch`, { ...opts, query: { tenant_id: tenantId ?? undefined, reason } }),

  // flags
  listFlags: (c: OwletlyClient, params?: { module?: string; tenant_id?: ID }, opts?: Opts) => c.get<List<FlagState>>('/ops/v1/flags', { ...opts, query: params }),
  moduleFlags: (c: OwletlyClient, id: string, tenantId?: ID | null, opts?: Opts) =>
    c.get<List<FlagState>>(`${m(id)}/flags`, { ...opts, query: { tenant_id: tenantId ?? undefined } }),
  getFlag: (c: OwletlyClient, key: string, opts?: Opts) => c.get<FlagDetail>(`/ops/v1/flags/${enc(key)}`, opts),
  putFlag: (c: OwletlyClient, input: PutFlagInput, opts?: Opts) => c.put<FlagState>('/ops/v1/flags', input, opts),
  clearFlag: (c: OwletlyClient, key: string, tenantId?: ID | null, reason?: string, opts?: Opts) =>
    c.delete<FlagState>(`/ops/v1/flags/${enc(key)}`, { ...opts, query: { tenant_id: tenantId ?? undefined, reason } }),

  // tenants
  listTenants: (c: OwletlyClient, params?: Paged & { q?: string; status?: TenantStatus }, opts?: Opts) => c.page<TenantRow>('/ops/v1/tenants', params, opts),
  createTenant: (c: OwletlyClient, input: CreateTenantInput, opts?: Opts) =>
    c.post<CreatedTenant>('/ops/v1/tenants', input, { idempotencyKey: true, ...opts }),
  /** Audited read (ops.tenant_data.viewed); pass a reason for the audit log. */
  getTenant: (c: OwletlyClient, id: ID, opts?: Opts & ReadReason) => {
    const { reason, ...rest } = opts ?? {}
    return c.get<TenantDetail>(`/ops/v1/tenants/${enc(id)}`, { ...rest, query: { reason } })
  },
  updateTenant: (c: OwletlyClient, id: ID, input: UpdateTenantInput, opts?: Opts) => c.patch<OpsTenant>(`/ops/v1/tenants/${enc(id)}`, input, opts),
  tenantModules: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<List<TenantModule>>(`/ops/v1/tenants/${enc(id)}/modules`, opts),
  /** The workspace's subscription and entitlements (contracts.Billing). Audited read; 503 `billing_unavailable` without billing. */
  tenantBilling: (c: OwletlyClient, id: ID, opts?: Opts & ReadReason) => {
    const { reason, ...rest } = opts ?? {}
    return c.get<TenantBilling>(`/ops/v1/tenants/${enc(id)}/billing`, { ...rest, query: { reason } })
  },
  /**
   * The workspace's POS day through pos (contracts.POSDays, B5): the sessions opened on `date` (default today in the
   * workspace's zone), per branch, whether till cash + recorded receipts = sales, and the receipts awaiting the
   * merchant's statement. Audited read; the reason is required (400 without one); 503 `pos_unavailable` without pos.
   */
  tenantPOSDay: (c: OwletlyClient, id: ID, params?: { date?: string; branch_id?: ID }, opts?: Opts & ReadReason) => {
    const { reason, ...rest } = opts ?? {}
    return c.get<PosDay>(`/ops/v1/tenants/${enc(id)}/pos/day`, { ...rest, query: { ...params, reason } })
  },
  /**
   * shield's calibration across the network (beta D6, fraud-scoring §9): every workspace's latest snapshot added up and
   * the workspaces counted by verdict, from three workspaces with labelled orders (suppressed below; aggregates only,
   * no workspace named). 503 `shield_unavailable` without shield.
   */
  shieldCalibration: (c: OwletlyClient, opts?: Opts) => c.get<NetworkCalibration>('/ops/v1/shield/calibration', opts),
  /** One workspace's calibration (its latest snapshot and 30 days). Audited read; the reason is required. */
  tenantShieldCalibration: (c: OwletlyClient, id: ID, opts?: Opts & ReadReason) => {
    const { reason, ...rest } = opts ?? {}
    return c.get<CalibrationView>(`/ops/v1/tenants/${enc(id)}/shield/calibration`, { ...rest, query: { reason } })
  },
  /**
   * Owletly's own revenue per settlement account and holder entity, currency, plan and month, with a reporting-currency
   * total and a reconciliation of the levels (ops.billing.read).
   */
  billingRevenue: (c: OwletlyClient, params?: RevenueParams, opts?: Opts) =>
    c.get<RevenueReport>('/ops/v1/billing/revenue', { ...opts, query: { ...params } }),
  /**
   * The same report as CSV text (row_type: detail | account_total | holder_total | currency_total | fx_rate |
   * reporting_account | reporting_holder | reporting_total | reconciliation).
   */
  billingRevenueCSV: (c: OwletlyClient, params?: RevenueParams, opts?: Opts) =>
    c.get<string>('/ops/v1/billing/revenue', { ...opts, query: { ...params, format: 'csv' } }),
  /** VAT / GST on Owletly's invoices per holder, regime, code and month (filing support; ops.billing.read). */
  billingTaxSummary: (c: OwletlyClient, params?: TaxSummaryParams, opts?: Opts) =>
    c.get<TaxSummary>('/ops/v1/billing/tax-summary', { ...opts, query: { ...params } }),
  billingTaxSummaryCSV: (c: OwletlyClient, params?: TaxSummaryParams, opts?: Opts) =>
    c.get<string>('/ops/v1/billing/tax-summary', { ...opts, query: { ...params, format: 'csv' } }),
  /**
   * The Bangladesh contingency panel (ops.flag.read). With `tenant_id` the read of that workspace is audited (pass a
   * `reason`). Switch with `putFlag`; record counsel's clearance with `patchSettings('billing', …)` and a reason.
   */
  paymentsContingency: (c: OwletlyClient, params?: { tenant_id?: ID } & ReadReason, opts?: Opts) =>
    c.get<ContingencyPanel>('/ops/v1/payments/contingency', { ...opts, query: params }),
  setTenantModule: (c: OwletlyClient, tenantId: ID, moduleId: string, enabled: boolean, opts?: Opts & { force?: boolean; reason?: string }) => {
    const { force, reason, ...rest } = opts ?? {}
    return c.put<SetModuleResult>(`/ops/v1/tenants/${enc(tenantId)}/modules/${enc(moduleId)}`, { enabled, force, reason }, rest)
  },

  // jobs
  listJobs: (c: OwletlyClient, params?: Paged & { status?: JobStatus; kind?: string; tenant_id?: ID } & ReadReason, opts?: Opts) =>
    c.page<Job>('/ops/v1/jobs', params, opts),
  jobStats: (c: OwletlyClient, opts?: Opts) => c.get<JobStats>('/ops/v1/jobs/stats', opts),
  /** A tenant job's payload is tenant data: the read is audited (`reason` explains it). */
  getJob: (c: OwletlyClient, id: ID, opts?: Opts & ReadReason) => {
    const { reason, ...rest } = opts ?? {}
    return c.get<Job>(`/ops/v1/jobs/${enc(id)}`, { ...rest, query: { reason } })
  },
  retryJob: (c: OwletlyClient, id: ID, reason?: string, opts?: Opts) =>
    c.post<Job>(`/ops/v1/jobs/${enc(id)}/retry`, reason ? { reason } : undefined, { idempotencyKey: true, ...opts }),
  cancelJob: (c: OwletlyClient, id: ID, reason: string, opts?: Opts) =>
    c.post<Job>(`/ops/v1/jobs/${enc(id)}/cancel`, { reason }, { idempotencyKey: true, ...opts }),

  // owletly connect (2026-12-05): connections across workspaces (ids and states only, not a workspace read) and one
  // connection's order links (failed imports by default; dismiss one with the action connect.dismiss_import; an
  // audited workspace read — `reason` explains it)
  connectConnections: (
    c: OwletlyClient,
    params?: { platform?: string; status?: 'active' | 'paused' | 'error' | 'disconnected'; limit?: number },
    opts?: Opts,
  ) => c.get<List<OpsConnectConnectionRow>>('/ops/v1/connect/connections', { ...opts, query: params }),
  connectOrderLinks: (
    c: OwletlyClient,
    tenantId: ID,
    connectionId: ID,
    params?: Paged & { status?: 'failed' | 'imported' | 'skipped' | 'all' } & ReadReason,
    opts?: Opts,
  ) => c.page<OpsConnectOrderLink>(`/ops/v1/tenants/${enc(tenantId)}/connect/connections/${enc(connectionId)}/order-links`, params, opts),

  // outbox & events
  getOutbox: (c: OwletlyClient, opts?: Opts) => c.get<OutboxStatus>('/ops/v1/outbox', opts),
  deadLetters: (c: OwletlyClient, params?: { consumer?: string; limit?: number }, opts?: Opts) =>
    c.get<List<DeadLetter>>('/ops/v1/outbox/dead-letters', { ...opts, query: params }),
  replayOutbox: (c: OwletlyClient, input: ReplayInput, opts?: Opts) =>
    c.post<ReplayResult>('/ops/v1/outbox/replay', input, { idempotencyKey: true, ...opts }),
  recentEvents: (
    c: OwletlyClient,
    params?: Paged & { type?: string; source?: string; tenant_id?: ID; since?: Timestamp; pending?: boolean } & ReadReason,
    opts?: Opts,
  ) => c.page<EventRecord>('/ops/v1/events/recent', params, opts),

  // audit
  listAudit: (
    c: OwletlyClient,
    params?: Paged & { module?: string; action?: string; tenant_id?: ID; actor?: string; actor_type?: AuditActorType; resource?: string; resource_id?: string; from?: Timestamp; to?: Timestamp } & ReadReason,
    opts?: Opts,
  ) => c.page<AuditEntry>('/ops/v1/audit', params, opts),

  // incidents
  listIncidents: (
    c: OwletlyClient,
    params?: Paged & { status?: IncidentStatus | 'open'; module?: string; severity?: IncidentSeverity; tenant_id?: ID; draft?: boolean },
    opts?: Opts,
  ) => c.page<Incident>('/ops/v1/incidents', params, opts),
  getIncident: (c: OwletlyClient, idOrCode: string, opts?: Opts) => c.get<Incident>(`/ops/v1/incidents/${enc(idOrCode)}`, opts),
  createIncident: (c: OwletlyClient, input: CreateIncidentInput, opts?: Opts) => c.post<Incident>('/ops/v1/incidents', input, { idempotencyKey: true, ...opts }),
  patchIncident: (c: OwletlyClient, idOrCode: string, input: PatchIncidentInput, opts?: Opts) => c.patch<Incident>(`/ops/v1/incidents/${enc(idOrCode)}`, input, opts),
  appendIncidentTimeline: (c: OwletlyClient, idOrCode: string, input: TimelineInput, opts?: Opts) =>
    c.post<Incident>(`/ops/v1/incidents/${enc(idOrCode)}/timeline`, input, { idempotencyKey: true, ...opts }),
  resolveIncident: (c: OwletlyClient, idOrCode: string, input?: ResolveIncidentInput, opts?: Opts) =>
    c.post<Incident>(`/ops/v1/incidents/${enc(idOrCode)}/resolve`, input ?? {}, { idempotencyKey: true, ...opts }),
  /** Drafts only (auto-opened by a kill switch); confirmed incidents are resolved, never deleted. */
  deleteIncident: (c: OwletlyClient, idOrCode: string, opts?: Opts) => c.delete<void>(`/ops/v1/incidents/${enc(idOrCode)}`, opts),

  // knowledge base (read-only markdown + images from OWLETLY_KB_DIR)
  listKb: (c: OwletlyClient, opts?: Opts) => c.get<List<KbEntry>>('/ops/v1/kb', opts),
  searchKb: (c: OwletlyClient, q: string, limit?: number, opts?: Opts) =>
    c.get<{ query: string; data: KbHit[] }>('/ops/v1/kb', { ...opts, query: { q, limit } }),
  getKbDoc: (c: OwletlyClient, path: string, opts?: Opts) => c.get<KbDocument>(`/ops/v1/kb/${kbPath(path)}`, opts),
  /** Path of a KB image (fetch it with the bearer token, e.g. into an object URL). */
  kbFilePath: (path: string) => `/ops/v1/kb/${kbPath(path)}`,

  // system & integrations
  system: (c: OwletlyClient, opts?: Opts) => c.get<SystemStatus>('/ops/v1/system', opts),
  metricsSummary: (c: OwletlyClient, prefixes?: string[], opts?: Opts) =>
    c.get<MetricsSummary>('/ops/v1/metrics/summary', { ...opts, query: { prefix: prefixes } }),
  integrations: (c: OwletlyClient, params?: Paged & { tenant_id?: ID } & ReadReason, opts?: Opts) =>
    c.get<IntegrationsView>('/ops/v1/integrations', { ...opts, query: params }),
  platformCredentials: (c: OwletlyClient, opts?: Opts) => c.get<PlatformCredentialsView>('/ops/v1/credentials', opts),

  // the training-data export (beta D5; ops.training_export.run, never a read-only operator)
  /**
   * Runs the de-identified export (reason required; default the last 30 days). 429 `rate_limited` after three attempts
   * in 24 hours (refused ones count), 422 `export_too_large` above 50 000 records, 503 `training_export_unconfigured`
   * without the pepper.
   */
  exportTraining: (c: OwletlyClient, input: { reason: string; since?: Timestamp; until?: Timestamp }, opts?: Opts) =>
    c.post<TrainingExport>('/ops/v1/training/exports', input, opts),
  /** The ledger: the manifests of earlier export attempts, newest first, with their outcome (ops.audit.read). */
  trainingExports: (c: OwletlyClient, opts?: Opts) => c.get<{ data: TrainingManifest[] }>('/ops/v1/training/exports', opts),
}

export type OpsApi = typeof ops

export const opsKeys = {
  all: ['ops'] as const,
  me: () => ['ops', 'me'] as const,
  overview: () => ['ops', 'overview'] as const,
  maintenance: () => ['ops', 'maintenance'] as const,
  modules: () => ['ops', 'modules'] as const,
  module: (id: string) => ['ops', 'modules', id] as const,
  moduleEvents: (id: string, params?: object) => ['ops', 'modules', id, 'events', params ?? {}] as const,
  moduleJobs: (id: string, params?: object) => ['ops', 'modules', id, 'jobs', params ?? {}] as const,
  moduleMetrics: (id: string) => ['ops', 'modules', id, 'metrics'] as const,
  actions: (id: string) => ['ops', 'modules', id, 'actions'] as const,
  settings: (id: string, tenantId?: ID | null) => ['ops', 'modules', id, 'settings', tenantId ?? 'global'] as const,
  killSwitches: (id?: string) => ['ops', 'kill-switches', id ?? '*'] as const,
  flags: (module?: string, tenantId?: ID | null) => ['ops', 'flags', module ?? '*', tenantId ?? 'global'] as const,
  flag: (key: string) => ['ops', 'flags', 'detail', key] as const,
  tenants: (params?: object) => ['ops', 'tenants', params ?? {}] as const,
  tenant: (id: ID) => ['ops', 'tenants', 'detail', id] as const,
  jobs: (params?: object) => ['ops', 'jobs', params ?? {}] as const,
  jobStats: () => ['ops', 'jobs', 'stats'] as const,
  outbox: () => ['ops', 'outbox'] as const,
  deadLetters: (consumer?: string) => ['ops', 'outbox', 'dead-letters', consumer ?? '*'] as const,
  events: (params?: object) => ['ops', 'events', params ?? {}] as const,
  audit: (params?: object) => ['ops', 'audit', params ?? {}] as const,
  incidents: (params?: object) => ['ops', 'incidents', params ?? {}] as const,
  incident: (idOrCode: string) => ['ops', 'incidents', 'detail', idOrCode] as const,
  kb: (path?: string) => ['ops', 'kb', path ?? ''] as const,
  kbSearch: (q: string) => ['ops', 'kb', 'search', q] as const,
  system: () => ['ops', 'system'] as const,
  metrics: (prefixes?: string[]) => ['ops', 'metrics', prefixes ?? []] as const,
  integrations: (tenantId?: ID | null) => ['ops', 'integrations', tenantId ?? 'all'] as const,
  platformCredentials: () => ['ops', 'platform-credentials'] as const,
  trainingExports: () => ['ops', 'training-exports'] as const,
  billingRevenue: (params?: object) => ['ops', 'billing', 'revenue', params ?? {}] as const,
  billingTaxSummary: (params?: object) => ['ops', 'billing', 'tax-summary', params ?? {}] as const,
  paymentsContingency: (tenantId?: ID | null) => ['ops', 'payments', 'contingency', tenantId ?? 'all'] as const,
  tenantPOSDay: (tenantId: ID, date?: string) => ['ops', 'tenants', 'detail', tenantId, 'pos-day', date ?? 'today'] as const,
  shieldCalibration: () => ['ops', 'shield', 'calibration'] as const,
  tenantShieldCalibration: (tenantId: ID) => ['ops', 'tenants', 'detail', tenantId, 'shield-calibration'] as const,
}
