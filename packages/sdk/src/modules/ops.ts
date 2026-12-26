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
import type { CalibrationReport, CalibrationView } from './shield'

type Opts = Omit<RequestOptions, 'body' | 'query'>

// ───────────────────────────── manifests (platform/module) ─────────────────────────────

export type Tier = 'platform' | 'core' | 'suite' | 'extension'
export type HealthStatus = 'ok' | 'degraded' | 'down'

/** Minimal JSON Schema object as sent by the API (rendered by @owletly/ui SchemaForm). */
export type JsonSchema = Record<string, unknown>

export interface Permission {
  key: string
  description: string
}
export interface SettingsSpec {
  schema: JsonSchema
  /** Secret defaults are masked. */
  defaults: Record<string, unknown>
}
export interface FlagSpec {
  key: string
  description: string
  default: boolean
}
export interface ActionSpec {
  key: string
  title: string
  description: string
  input_schema?: JsonSchema
  dangerous: boolean
  scope: 'tenant' | 'global'
}

export interface Manifest {
  id: string
  product: string
  name: string
  tagline: string
  color: string
  version: string
  tier: Tier
  depends_on: string[]
  permissions: Permission[]
  settings: SettingsSpec
  flags: FlagSpec[]
  actions: ActionSpec[]
  publishes: string[]
  consumes: string[]
  integrations: string[]
  metrics: string[]
}

export interface Health {
  status: HealthStatus
  details?: Record<string, unknown>
}

export interface Capabilities {
  router: boolean
  public_router: boolean
  hook_router: boolean
  subscriber: boolean
  action_runner: boolean
  health_checker: boolean
  starter: boolean
  seeder: boolean
  migrations: boolean
}

export type KillSwitchScope = 'global' | 'tenant'

export interface KillSwitch {
  id: ID
  module_id: string
  /** null = global (all tenants) */
  tenant_id: ID | null
  reason: string
  engaged_by: string
  engaged_at: Timestamp
  scope?: KillSwitchScope
  /** Incident the switch belongs to (auto-opened draft or the one named in the request). */
  incident_code?: string
  incident_id?: ID
  /** true when engaging auto-opened a DRAFT incident (setting auto_incident_on_kill_switch). */
  incident_created?: boolean
}

export interface Enablement {
  enabled: number
  disabled: number
}

export interface ConsumerInfo {
  name: string
  module: string
  types: string[]
  max_attempts: number
}

export interface ModuleSummary {
  manifest: Manifest
  health: Health
  enablement: Enablement
  kill_switches: KillSwitch[]
  capabilities?: Capabilities
  /** Tenants with a settings override for this module. */
  settings_overrides?: number
  consumers?: ConsumerInfo[]
  /** Ports (contracts) this module provides. */
  ports?: string[]
  /** Platform-tier / protected: cannot be killed or disabled. */
  protected?: boolean
}

export interface Migration {
  version: number
  name?: string
  applied_at: Timestamp | null
  duration_ms?: number
}

export interface JobKind {
  kind: string
  /** nanoseconds (Go time.Duration) for periodic kinds */
  every?: number
  timeout: number
  max_attempts: number
}

export interface ModuleEventStats {
  published_24h_by_type: Record<string, number>
  outbox_pending: number
  /** consumer → processed|dead → count (last 24 h; dead letters always) */
  consumers_24h: Record<string, Record<string, number>>
  dead_letters: number
}

export interface ActionRun {
  at: Timestamp
  actor: string
  ok: boolean
}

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

export interface MetricSample {
  name: string
  labels?: Record<string, string>
  value: number
}

export interface ModuleMetrics {
  module_id: string
  declared: string[]
  /** This API replica's Prometheus samples "<module>_*" since process start. */
  process: MetricSample[]
  /** http_requests_total{module=<id>} on this replica. */
  http: MetricSample[]
  /** Database-derived, cluster-wide. */
  events: ModuleEventStats
  jobs: Record<string, number>
  generated_at: Timestamp
  note: string
}

// ───────────────────────────── settings & flags ─────────────────────────────

export interface LayerMeta {
  exists: boolean
  version: number
  updated_by?: string
  updated_at?: Timestamp
}

export interface SecretField {
  /** dotted path, e.g. "credentials.steadfast.api_key" */
  path: string
  configured: boolean
}

export interface SettingsView {
  module_id: string
  tenant_id: ID | null
  schema: JsonSchema
  defaults: Record<string, unknown>
  /** Global override layer (null when unset). */
  global: Record<string, unknown> | null
  /** Tenant override layer (only when tenant_id was asked). */
  tenant: Record<string, unknown> | null
  /** defaults ⊕ global ⊕ tenant */
  effective: Record<string, unknown>
  global_meta: LayerMeta
  tenant_meta?: LayerMeta
  /** Concrete secret locations in `effective` and whether each is set. */
  secrets: SecretField[]
  /** Schema paths of secrets ("*" = any key, "[]" = any element). */
  secret_paths: string[]
  tenant_overrides: number
  /** true for ops itself (no tenant layer). */
  global_only: boolean
  /**
   * Settings only the platform-wide layer may set (schema "x-global-only"): a workspace value is refused with 422
   * settings_invalid / global_only; `null` in a workspace layer clears a value stored before the path became
   * platform-wide (the null itself is not stored). Added 2026-12-05.
   */
  global_only_paths?: string[]
}

/** A connection in the cross-workspace list (GET /ops/v1/connect/connections): ids and states only. */
export interface OpsConnectConnectionRow {
  tenant_id: ID
  connection_id: ID
  platform: string
  status: 'active' | 'paused' | 'error' | 'disconnected'
  mode: string
  connected_at: Timestamp
  disconnected_at?: Timestamp
  last_error_code?: string
  ops_killed: boolean
  failed_imports: number
}

/**
 * A settlement reconciliation item across workspaces (action connect.list_reconciliation_items {status?}, open by
 * default; 2026-12-08): ids, reason, amounts (minor units), times; never the report's text.
 */
export interface OpsReconciliationRow {
  id: ID
  tenant_id: ID
  connection_id: ID
  platform: string
  import_id: ID
  external_order_id?: string
  reason: 'no_order' | 'amount_mismatch' | 'already_settled' | 'currency_mismatch' | 'refund_unrecorded' | 'not_collected' | 'unknown_line'
  gross_minor: number
  fee_minor: number
  refund_minor: number
  expected_minor?: number
  currency: string
  status: 'open' | 'accepted' | 'ignored' | 'resolved'
  attempts: number
  created_at: Timestamp
  updated_at: Timestamp
}

/**
 * An owner's open request to dismiss a failed import the channel may have paid out (NEW-33), across workspaces
 * (action connect.list_dismiss_requests; decide with connect.dismiss_import; 2026-12-08).
 */
export interface OpsDismissRequest {
  link_id: ID
  tenant_id: ID
  connection_id: ID
  platform: string
  external_order_id: string
  external_number?: string
  platform_collected: boolean
  requested_at: Timestamp
  requested_by: string
  reason: string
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

export interface FlagState {
  key: string
  module: string
  description: string
  default: boolean
  global: boolean | null
  tenant: boolean | null
  effective: boolean
}

export interface FlagOverride {
  tenant_id: ID | null
  slug?: string
  enabled: boolean
  updated_by: string
  updated_at: Timestamp
}

export interface FlagDetail extends FlagState {
  overrides: FlagOverride[]
}

export interface PutFlagInput {
  key: string
  /** null removes the override at that layer. */
  value: boolean | null
  tenant_id?: ID | null
  reason?: string
}

// ───────────────────────────── actions & kill switch ─────────────────────────────

export interface RunActionInput {
  input?: unknown
  tenant_id?: ID | null
  /** Required (true) for dangerous actions; the server rejects without it. */
  confirm?: boolean
  reason?: string
}

export interface ActionResult {
  action: string
  module_id: string
  ok: boolean
  result?: unknown
  tenant_id: ID | null
  dangerous: boolean
  duration_ms: number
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

export interface KillSwitchInput {
  reason: string
  tenant_id?: ID | null
  /** Link to an existing incident (INC-NNNN in the reason works too). */
  incident_code?: string
  /** Second operator approving a global switch (setting require_incident_for_global_kill). */
  approved_by?: string
}

export interface ReleaseResult {
  released: boolean
  kill_switch: KillSwitch | null
  incident_codes: string[]
}

// ───────────────────────────── tenants ─────────────────────────────

export type TenantStatus = 'active' | 'suspended' | 'archived'

export interface OpsTenant {
  id: ID
  slug: string
  name: string
  status: TenantStatus | (string & {})
  country: string
  currency: string
  timezone: string
  locale: string
  plan: string
  metadata?: Record<string, unknown>
  created_at: Timestamp
  updated_at: Timestamp
}

/** A row of GET /ops/v1/tenants. */
export interface TenantRow extends OpsTenant {
  disabled_modules: number
  /** engaged tenant-scoped kill switches */
  kill_switches: number
}

export interface TenantModule {
  module_id: string
  name: string
  tier: Tier
  enabled: boolean
  killed: boolean
  killed_scope?: KillSwitchScope
  depends_on: string[]
}

export interface TenantUsage {
  orders_today: number
  orders_7d: number
  /** currency → minor units (paisa) */
  order_value_today_minor: Record<string, number>
  events_24h: number
  events_by_source_24h: Record<string, number>
  jobs: Record<string, number>
  dead_letters: number
  audit_entries_30d: number
  last_activity_at: Timestamp | null
  settings_overrides: string[]
  flag_overrides: Record<string, boolean>
  open_incidents: number
}

export interface TenantDetail extends OpsTenant {
  modules: Record<string, boolean>
  module_states: TenantModule[]
  /** tenant-scoped switches (global ones show in module_states[].killed) */
  kill_switches: KillSwitch[]
  usage: TenantUsage
}

export interface OwnerInput {
  email: string
  name?: string
  /** Optional; identity generates a temporary password otherwise (returned once). */
  password?: string
}

export interface CreateTenantInput {
  slug: string
  name: string
  country?: string
  currency?: string
  timezone?: string
  locale?: string
  plan?: 'trial' | 'demo' | 'starter' | 'growth' | 'scale' | 'enterprise' | 'internal'
  metadata?: Record<string, unknown>
  /** Initial enablement (default: every module on). */
  modules?: Record<string, boolean>
  owner?: OwnerInput
  reason?: string
}

export interface OwnerResult {
  user_id: ID
  email: string
  name: string
  /** false = an existing account was added as owner */
  created: boolean
  /** Shown once. */
  temporary_password?: string
}

export interface CreatedTenant {
  tenant: OpsTenant
  modules: Record<string, boolean>
  owner: OwnerResult | null
}

export interface UpdateTenantInput {
  name?: string
  /** suspended → every /v1 request of the tenant answers 403 tenant_suspended */
  status?: TenantStatus
  plan?: string
  timezone?: string
  locale?: string
  /** Merged into the stored metadata (null removes a key). */
  metadata?: Record<string, unknown>
  reason?: string
}

export interface SetModuleInput {
  enabled: boolean
  /** Disable even though enabled modules depend on it. */
  force?: boolean
  reason?: string
}

export interface SetModuleResult {
  tenant_id: ID
  module_id: string
  enabled: boolean
  changed: boolean
}

// ───────────────────────────── jobs, outbox, events ─────────────────────────────

export type JobStatus = 'pending' | 'running' | 'done' | 'failed' | 'dead'

export interface Job {
  id: ID
  kind: string
  tenant_id: ID | null
  status: JobStatus | (string & {})
  attempts: number
  max_attempts: number
  run_at: Timestamp
  unique_key?: string
  last_error?: string | null
  payload?: unknown
  every?: number
  locked_by?: string
  created_at: Timestamp
  updated_at: Timestamp
  finished_at?: Timestamp | null
}

export interface JobKindStats {
  kind: string
  pending: number
  running: number
  failed: number
  dead: number
  done: number
}

export interface JobStats {
  by_status: Record<string, number>
  by_kind: JobKindStats[]
  /** How long the oldest due job (pending or failed, its time passed) of any kind has waited, in seconds. */
  oldest_due_seconds: number
  /**
   * The same for the kinds this owletly-core's workers run (`registered_kinds`): a row of a kind no worker runs is never
   * claimed and does not count. 0 when none is due. Added 2026-12-18 (BUG-1041); older servers omit it.
   */
  oldest_due_registered_seconds?: number
  registered_kinds: JobKind[]
}

export interface ModuleJobs extends Page<Job> {
  stats: JobKindStats[]
  kinds: JobKind[]
}

export interface OutboxError {
  id: ID
  type: string
  attempts: number
  last_error: string
  next_attempt_at: Timestamp
}

export interface DeadLetter {
  consumer: string
  event_id: ID
  tenant_id: ID | null
  event_type: string
  attempts: number
  last_error: string
  at: Timestamp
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

export interface ReplayInput {
  consumer?: string
  event_id?: ID
  ids?: ID[]
  /** Replay every dead letter (of `consumer`, if set). */
  all?: boolean
  /** Make failing outbox rows due now (optionally only `type` prefix). */
  retry_failing?: boolean
  type?: string
  reason?: string
}

export interface ReplayResult {
  replayed: number
  missing: ID[]
  retried_now: number
  consumer_scope: string
}

export interface EventRecord {
  id: ID
  type: string
  tenant_id: ID | null
  source: string
  subject: string
  version: number
  correlation_id: string
  causation_id: string
  data: unknown
  occurred_at: Timestamp
  created_at: Timestamp
  published_at?: Timestamp | null
  attempts: number
  last_error?: string
  /** Consumed-event views (GET modules/{id}/events?kind=consumed). */
  consumer?: string
  consume_status?: 'processed' | 'dead'
  consumed_at?: Timestamp
}

// ───────────────────────────── audit, incidents, kb, system ─────────────────────────────

export type AuditActorType = 'user' | 'api_key' | 'agent' | 'system' | 'platform_admin'

/** Every actor type, for the audit page's filter. */
export const AUDIT_ACTOR_TYPES: readonly AuditActorType[] = ['user', 'api_key', 'agent', 'system', 'platform_admin']

export interface AuditEntry {
  id: ID
  at: Timestamp
  /** `agent`: the owlKEEPER autopilot's agent principal (ADR-0030); its rows' request_id is `pilot:<proposal id>`. */
  actor: { type: AuditActorType | (string & {}); id: string; name: string }
  tenant_id: ID | null
  action: string
  resource: string
  resource_id: string
  before?: unknown
  after?: unknown
  ip?: string
  request_id?: string
}

export type IncidentSeverity = 'sev1' | 'sev2' | 'sev3' | 'sev4'
export type IncidentStatus = 'investigating' | 'identified' | 'monitoring' | 'resolved'

export interface IncidentTimelineEntry {
  at: Timestamp
  author: string
  status?: IncidentStatus
  note: string
}

export interface Incident {
  id: ID
  tenant_id: ID | null
  code: string
  title: string
  severity: IncidentSeverity
  status: IncidentStatus
  module_id: string
  summary: string
  timeline: IncidentTimelineEntry[]
  root_cause?: string
  opened_by: string
  opened_at: Timestamp
  resolved_at: Timestamp | null
  updated_at: Timestamp
  /** Auto-opened by a kill switch and not confirmed yet. */
  draft: boolean
  /** Who opened it: an operator, a kill switch, the demo seed, or a module through ops' Incidents port (module_id names it; the autopilot's anomaly stop). */
  source: 'manual' | 'kill_switch' | 'seed' | 'module' | (string & {})
}

export interface CreateIncidentInput {
  title: string
  severity: IncidentSeverity
  module_id?: string
  tenant_id?: ID | null
  summary?: string
}

export interface PatchIncidentInput {
  title?: string
  status?: IncidentStatus
  severity?: IncidentSeverity
  module_id?: string
  note?: string
  root_cause?: string
  summary?: string
  /** false confirms an auto-opened draft. */
  draft?: false
}

export interface TimelineInput {
  note: string
  status?: IncidentStatus
}

export interface ResolveIncidentInput {
  root_cause?: string
  note?: string
}

export interface KbEntry {
  path: string
  title: string
  kind: 'file' | 'dir'
  size?: number
  media_type?: string
  updated_at?: Timestamp
}

export interface KbDocument {
  path: string
  title: string
  markdown: string
  size?: number
  updated_at?: Timestamp
}

export interface KbHit {
  path: string
  title: string
  snippet: string
  score: number
}

export interface SystemComponent {
  status: HealthStatus | 'disabled'
  critical: boolean
  latency_ms: number
  error?: string
}

export interface MaintenanceView {
  /** the setting */
  enabled: boolean
  /** enabled and not past `until` */
  active: boolean
  message: string
  until: string
  retry_after_seconds: number
  /** Always contains identity (ops and identity are never blocked). */
  exempt_modules: string[]
  allow_platform_admins: boolean
  block_hooks: boolean
  allowed_tenant_ids: ID[]
  /** true once the platform router calls the ops guard (covers /public and /hooks too). */
  guard_wired: boolean
}

export interface MaintenanceInput {
  enabled: boolean
  message?: string
  /** RFC 3339 end of the window ("" = until switched off). */
  until?: string
  retry_after_seconds?: number
  reason?: string
}

export interface PortInfo {
  port: string
  provider: string
}

export interface SystemStatus {
  status: HealthStatus
  info: { service: string; version: string; go_version: string; env: string; role: string; started_at: Timestamp }
  uptime_seconds: number
  components: Record<string, SystemComponent>
  relay_mode?: string
  integrations_mode?: string
  modules?: string[]
  ports?: PortInfo[]
  job_kinds?: JobKind[]
  consumers?: ConsumerInfo[]
  maintenance?: MaintenanceView
  kb_available?: boolean
  env?: string
  alpha?: boolean
  disposable?: boolean
  /** What owletly-brain reports it runs (beta D4): the AI profile and the committed model review behind it. */
  ai?: AIDeployment
}

/** One committed model review (services/brain/scorecards/<run>/REVIEW.md); never the rater's name. */
export interface ModelReview {
  /** The run folder, `<YYYY-MM-DD>-<label>`. */
  run: string
  status: 'pending' | 'accepted' | 'rejected' | string
  /** The folder passes the scorecards checker (CI). */
  valid: boolean
  date?: string
  profile?: string
  model_file?: string
  accepted_replies: number
  rejected_replies: number
}

/**
 * One training-data export's manifest (beta D5; POST/GET /ops/v1/training/exports). Owletly keeps this, never the data:
 * the consented first-party records of the workspaces opted in when it ran, under keyed pseudonyms.
 */
export interface TrainingManifest {
  id: ID
  /**
   * The attempt's outcome. Every attempt counts toward the three a day, refused and failed ones too; only an exported
   * one holds data (its sha256 is set).
   */
  outcome: 'running' | 'exported' | 'too_large' | 'failed'
  format: string
  format_version: number
  created_at: Timestamp
  created_by: string
  reason: string
  since: Timestamp
  until: Timestamp
  rule: string
  /** Identifies OWLETLY_TRAINING_EXPORT_PEPPER without revealing it (the same pepper, the same pseudonyms). */
  pepper_fingerprint: string
  versions: Record<string, unknown>
  sources: string[]
  workspaces: number
  workspaces_not_opted_in: number
  /** Records per kind: message, order, listing_draft. */
  counts: Record<string, number>
  records: number
  /** Records a module offered that were not eligible: left out; anything but 0 is a defect to report. */
  rejected: number
  bytes: number
  /** SHA-256 (hex) of data_jsonl. */
  sha256: string
}

/** POST /ops/v1/training/exports: the manifest and the data, handed over once (JSON Lines). */
export interface TrainingExport {
  manifest: TrainingManifest
  data_jsonl: string
}

/**
 * GET /ops/v1/shield/calibration (beta D6): the network's calibration and the workspaces counted by verdict. It names no
 * workspace: one workspace's figures are `tenantShieldCalibration`, which needs an access reason and is audited. Below
 * `min_workspaces` (3) workspaces with labelled orders it is `suppressed`: the sums would be one workspace's own figures
 * (or one audited read away from them), so `combined` is null and `spread` carries only `workspaces`.
 */
export interface NetworkCalibration {
  /** Every workspace's latest snapshot added up (sums added, metrics recomputed); null before any snapshot or while suppressed. */
  combined: CalibrationReport | null
  /** The workspaces with a snapshot, by what their latest one says (the verdicts of `calibrationVerdict`); only `workspaces` while suppressed. */
  spread: CalibrationSpread
  /** Fewer than `min_workspaces` workspaces have labelled orders. */
  suppressed: boolean
  /** Workspaces whose latest snapshot has labelled orders. */
  contributing: number
  /** The view's threshold (contracts.CalibrationMinWorkspaces). */
  min_workspaces: number
}

/** How many workspaces stand where (beta D6, the network calibration view). */
export interface CalibrationSpread {
  workspaces: number
  /** No labelled order in the window. */
  none: number
  /** Labelled orders, fewer than `min_labels`. */
  gathering: number
  /** Ready, Brier skill above 0. */
  skilled: number
  /** Ready, Brier skill 0 or below. */
  unskilled: number
}

/** GET /ops/v1/system → ai: owletly-brain's deployment report (GET /v1/info → deployment), or why there is none. */
export interface AIDeployment {
  brain_configured: boolean
  /** deploy/ai/profiles name (vps-16gb, …); "" = no local model (the 8 GB default: rules and templates). */
  ai_profile?: string
  /** The self-hosted model is a backend of the brain's chain. */
  selfhosted?: boolean
  model_review?: ModelReview | null
  /** A valid accepted review exists for the profile: llm_enabled may be switched on for a consenting workspace. */
  model_review_accepted?: boolean
  error?: string
}

export interface MetricsSummary {
  generated_at: Timestamp
  samples: MetricSample[]
  /** metric name → sum over label sets */
  totals: Record<string, number>
}

// ───────────────────────────── platform credentials (D-1676) ─────────────────────────────

/** One OWLETLY_<PROVIDER>_<FIELD> variable of the server environment: presence, never the value. */
export interface PlatformCredentialVariable {
  env: string
  key: string
  set: boolean
  /** The provider is configured without it. */
  optional: boolean
  /** A public identifier (app id, client id, publishable key, sender id): `value` is shown. */
  public: boolean
  /** "••••last4" of a set value. */
  hint?: string
  /** The whole value, public identifiers only. */
  value?: string
}

export interface PlatformCredentialProvider {
  provider: string
  /** Every required variable is set. */
  configured: boolean
  variables: PlatformCredentialVariable[]
}

/**
 * GET /ops/v1/credentials — Owletly's own credentials at external providers as the server environment holds
 * them (deploy/prod/.env, D-1676): read once at start, never stored or entered through ops. Presence only.
 */
export interface PlatformCredentialsView {
  providers: PlatformCredentialProvider[]
  /** Provider names that are configured (sorted). */
  configured: string[]
  /** Where the variables are documented (deploy/prod/.env.example §5.7). */
  template: string
}

// ───────────────────────────── overview & integrations ─────────────────────────────

export interface IntegrationKind {
  kind: string
  owner: string
  adapters: string[]
}

export interface IntegrationModes {
  mode: 'simulator' | 'live' | (string & {})
  simulated: boolean
  brain_configured: boolean
  kinds: IntegrationKind[]
}

export interface ModuleHealthRow {
  id: string
  name: string
  product: string
  tier: Tier
  color: string
  status: HealthStatus
  details?: Record<string, unknown>
  enabled_tenants: number
  disabled_tenants: number
  killed_global: boolean
  killed_tenants: number
  dead_letters: number
  jobs_failed: number
  jobs_dead: number
  jobs_pending: number
  maintenance_exempt: boolean
}

export interface Overview {
  generated_at: Timestamp
  /** status → count, plus "total" */
  tenants: Record<string, number>
  orders_today: {
    count: number
    /** currency → minor units */
    value_minor: Record<string, number>
    by_tenant: { tenant_id: ID; slug: string; name: string; count: number }[]
    source: string
  }
  events: { per_minute: number; window_minutes: number; in_window: number; last_24h: number }
  outbox: { mode: string; pending: number; failed: number; dead_letters: number; oldest_pending_seconds: number; published_last_hour: number }
  jobs: { pending: number; running: number; failed: number; dead: number; oldest_due_seconds: number }
  modules: ModuleHealthRow[]
  integrations: IntegrationModes
  maintenance: MaintenanceView
  kill_switches: number
  /** severity → count, plus "total" */
  open_incidents: Record<string, number>
  system: SystemStatus
  /** Platform billing (ADR-0021 Flow A); absent without the billing module. */
  billing?: BillingOverview
}

/** Subscriptions by status and monthly recurring revenue per currency (paid-up and dunning subscriptions; yearly / 12). */
export interface BillingOverview {
  /** status → count: active, trialing, past_due, grace, suspended, cancelled, none */
  subscriptions: Record<string, number>
  /** currency → minor units per month */
  mrr_minor: Record<string, number>
  /** `port_stats` (billing's own statistics) | `per_tenant` (scanned through the port, at most 2,000 workspaces) */
  source: string
  tenants_scanned?: number
  complete: boolean
}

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

/** One of a workspace's Owletly invoices in GET /ops/v1/tenants/{id}/billing (contracts.InvoiceSummary). */
export interface TenantInvoice {
  id: ID
  number: string
  /** subscribe | renewal | upgrade | provider | tokens … */
  kind: string
  plan: string
  rail: string
  /** open | paid | void (a mirrored card invoice may be uncollectible) */
  status: string
  currency: string
  amount_minor: number
  /** amount_minor less VAT withheld at source */
  amount_due_minor: number
  /** settlement account: bkash | nagad | stripe */
  account: string
  period_start: Timestamp
  period_end: Timestamp
  due_at: Timestamp
  paid_at?: Timestamp
  payment_ref?: string
  voided_at?: Timestamp
  /** why it was voided */
  reason?: string
  issued_at: Timestamp
  updated_at: Timestamp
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

/** Money figures of one group in its currency (minor units). collected + vat_withheld = paid invoice totals. */
export interface RevenueFigures {
  /**
   * Invoices issued in the period. One voided in its own month never counts; one voided in a later month counts here
   * and is reversed in its void month (`voided_*`), so a closed month never changes (P2-08). A period ending inside a
   * month is reported as at its end: an invoice voided after it counts here and is reversed where the void falls (BUG-0548).
   */
  invoiced_minor: number
  invoiced_net_minor: number
  invoiced_tax_minor: number
  /** Invoices of earlier months (or periods) voided in the period (the reversal); invoiced − voided = the period's net invoicing. */
  voided_minor?: number
  voided_net_minor?: number
  voided_tax_minor?: number
  collected_minor: number
  /** VAT withheld at source by Bangladeshi customers (Mushak-6.6): paid VAT, never a receivable. */
  vat_withheld_minor: number
  tax_collected_minor: number
  refunded_minor: number
  refunded_tax_minor: number
  outstanding_minor: number
  /** Excluding VAT / GST: paid nets − refund nets. */
  net_revenue_minor: number
  invoices: number
  paid_invoices: number
  refunds: number
  /** Reversals counted in voided_* (servers before 2026-12-08 omit them). */
  voids?: number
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

/** Tax is the holder's liability per rail regime, whichever account collected the money (never split by account). */
export interface RevenueTaxRow {
  holder: ReportHolder
  country: string
  /** BD_VAT | AU_GST | UNCONFIGURED | LEGACY */
  regime: string
  currency: string
  tax_collected_minor: number
  vat_withheld_minor: number
  refunded_tax_minor: number
}

/** MRR is holder-level: a Bangladeshi payer chooses bKash or Nagad at every payment. */
export interface MRRRow {
  holder: ReportHolder
  holder_entity: string
  currency: string
  subscriptions: number
  mrr_minor: number
  mrr_net_minor: number
  arr_minor: number
  arr_net_minor: number
}

export interface FXRateUsed {
  from: string
  to: string
  rate: string
  as_of: string
  source: string
  /** Derived from the reverse pair (1 / rate). */
  inverted: boolean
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

/** Proof that the levels add up; `balanced: false` is a defect to report, never to "fix" by hand. */
export interface RevenueReconciliation {
  balanced: boolean
  checked: number
  mismatches: string[]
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

/** One holder × regime × code × currency × month (filing support, not a return). */
export interface TaxSummaryRow {
  holder: ReportHolder
  holder_entity: string
  country: string
  regime: string
  tax_name: string
  code: string
  rate_bps: number
  currency: string
  period: string
  invoices: number
  taxable_minor: number
  tax_minor: number
  tax_paid_minor: number
  vat_withheld_minor: number
  certificates_pending: number
  credit_notes: number
  credit_note_tax_minor: number
  /**
   * Voids in the period of invoices counted in an earlier one: a decreasing adjustment, like the revenue report's
   * voided figures (an invoice voided after its month stays in that month; BUG-0990, 2026-12-18). Older servers omit them.
   */
  voids?: number
  voided_taxable_minor?: number
  voided_tax_minor?: number
  /** tax_minor − credit_note_tax_minor − voided_tax_minor. */
  net_tax_minor: number
  verified_by_adviser: boolean
}

/** GET /ops/v1/billing/tax-summary. */
export interface TaxSummary {
  from: Timestamp
  to: Timestamp
  /** A calendar-date period (each issuing entity's own days). From 2026-12-12. */
  from_date?: string
  to_date?: string
  generated_at: Timestamp
  rows: TaxSummaryRow[]
  legacy_invoices: number
  notes: string[]
}

/**
 * GET /ops/v1/payments/contingency (ops.flag.read; from 2026-12-03): ONE panel for the Bangladesh contingency
 * (D-585 / D-586) — every switch involved globally and, with `tenant_id`, for one workspace; the counsel gate; billing's
 * side; the workspace's subscription and Flow B providers. It changes nothing: switch with `putFlag` (audited).
 * Engaging `billing.bd_card_contingency` in live mode answers 422 `counsel_not_cleared` until billing's setting
 * `bd_card_contingency_counsel_cleared` is true (set with a reason); turning anything off is never blocked.
 */
export interface ContingencyPanel {
  generated_at: Timestamp
  engaged: ContingencyEngaged
  switches: ContingencySwitch[]
  counsel: ContingencyCounsel
  /** Billing's side: card currency, issuer, holder, account, platform credential readiness, workspaces on the card rail. */
  billing: Record<string, unknown> | null
  tenant?: ContingencyTenant
  /** The operator procedure (kb path). */
  runbook: string
}

export type ContingencySide = 'shopper' | 'subscription'
export type ContingencySwitchKind = 'kill' | 'contingency' | 'live_mode' | 'dunning'

export interface ContingencySwitch {
  key: string
  module: string
  side: ContingencySide
  provider?: 'bkash' | 'nagad' | 'sslcommerz' | 'stripe'
  kind: ContingencySwitchKind
  purpose: string
  /** Declared by a deployed module (false: that module is not registered). */
  registered: boolean
  default: boolean
  global: boolean | null
  global_effective: boolean
  /** With tenant_id only. */
  tenant?: boolean | null
  tenant_effective?: boolean
  /** Per-workspace overrides (pilots). */
  overrides: FlagOverride[]
}

export interface ContingencyEngaged {
  /** payments.bd_card_contingency, globally. */
  shopper: boolean
  /** billing.bd_card_contingency, globally. */
  subscription: boolean
  /** Kill flags switched off globally. */
  killed_global: string[]
  shopper_tenants: number
  subscription_tenants: number
}

export interface ContingencyCounsel {
  /** Billing offers the gate. */
  available: boolean
  /** Billing takes real money now (live integrations, settings mode live, flag billing.live_mode). */
  live: boolean
  counsel_cleared: boolean
  /** Live and not cleared: engaging the subscription contingency is refused. */
  blocked: boolean
  /** "billing.bd_card_contingency_counsel_cleared" */
  setting: string
  /** Show it next to the switch, always. */
  warning?: string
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

export interface MaskedSecret {
  path: string
  configured: boolean
  masked?: string
}

export interface ProviderStatus {
  /** "courier.steadfast" */
  key: string
  kind: string
  name: string
  mode: 'simulator' | 'live' | 'not_configured' | 'local' | (string & {})
  configured: boolean
  credentials: MaskedSecret[]
}

export interface IntegrationsView extends IntegrationModes {
  tenant_id: ID | null
  modules: { module_id: string; providers: ProviderStatus[]; other_credentials: MaskedSecret[] }[]
  /** Without tenant_id: a page of tenants with key → mode, and payment provider → "ready (<mode>)" | the reason it cannot take payments. */
  tenants?: { tenant_id: ID; slug: string; name: string; status: string; providers: Record<string, string>; payments?: Record<string, string> }[]
  next_cursor?: string | null
  /** With tenant_id: the tenant's payment providers. */
  payment_providers?: OpsPaymentProvider[]
  /** With tenant_id: the operator's override of those providers (absent without the payments module). From 2026-12-18. */
  payment_provider_override?: OpsPaymentProviderOverride
}

/**
 * An operator's override of a tenant's payment providers (ADR-0021 §3; founders' default of 2026-12-18, BUG-0481). It
 * only ever narrows the country pack: `allowed` are the providers an override may keep now (the pack's own, a dormant
 * contingency's only while its switch is on); `providers` are the ones it keeps, `withheld` the pack's providers it
 * takes away now (reason `operator_override`). Set it with `PAYMENT_OVERRIDE_ACTIONS.set` (input `{ providers, reason }`)
 * and clear it with `PAYMENT_OVERRIDE_ACTIONS.clear` (input `{ reason }`); both are audited and the reason is shown to
 * the workspace's owners.
 */
export interface OpsPaymentProviderOverride {
  allowed: string[]
  active: boolean
  providers: string[]
  withheld: string[]
  reason?: string
  /** The operator (audit actor) who set it; never shown to the merchant. */
  set_by?: string
  set_at?: Timestamp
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
