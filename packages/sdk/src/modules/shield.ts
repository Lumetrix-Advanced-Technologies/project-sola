/**
 * shield — COD risk scoring (Shield Risk Score v2), verification (voice call / advance fee), courier dispatch
 * and the Sola network blacklist.
 * Server: services/core/internal/modules/shield · docs: kb/architecture/modules/shield.md,
 * kb/architecture/fraud-scoring.md (binding algorithm).
 *
 * Two surfaces:
 *
 *  1. TENANT (`/v1/shield/…`, bearer token). Reads need `shield.read` (every role). Overrides and refunds need
 *     `shield.override`; retrying calls / re-assessing needs `shield.verification.manage`; booking, cancelling
 *     and refreshing parcels and recording courier payouts need `shield.dispatch.manage` (warehouse role);
 *     blacklist reports need `shield.blacklist.manage`; settings need `shield.settings.manage`.
 *  2. PUBLIC (`/public/v1/shield/advance/{token}`, no credentials): the advance-fee payment step. The token is the
 *     checkout `advance_fee` link token (or shield's own `sa1.` token). `payAdvance` returns the wallet URL to send
 *     the customer to; the wallet brings them back through shield's callback, which verifies the payment
 *     server-side and redirects to `return_url?payment=paid|failed|pending|unallocated`.
 *
 * Money is `<name>_minor` (integer paisa) + `currency` (BDT). Scores are 0–100; `probability`/`confidence` are
 * floats. Lists are cursor-paginated (`?limit=` 50 default, 200 max). Times are RFC 3339.
 */
import type { RequestOptions, SolaClient } from '../client'
import type { ID, OrderStatus, Page, Timestamp } from '../types'

type Opts = Omit<RequestOptions, 'body' | 'query'>
type PublicOpts = Omit<Opts, 'auth'>

const enc = encodeURIComponent
const API = '/v1/shield'
const PUB = '/public/v1/shield'

// ── enums ────────────────────────────────────────────────────────────────────────────────────

export type Decision = 'auto_approve' | 'voice_confirm' | 'advance_fee'
export type OverrideDecision = Decision | 'cancel'
export type DecisionBasis = 'score' | 'prepaid' | 'new_customer_policy' | 'blacklist_rule'
/** Binding reason codes (fraud-scoring §5). Localise the UI by `code`; `detail` is an English template. */
export type ReasonCode =
  | 'BLACKLISTED'
  | 'VELOCITY'
  | 'HIGH_VALUE_NEW'
  | 'POOR_ADDRESS'
  | 'LOYAL_CUSTOMER'
  | 'NEW_CUSTOMER'
  | 'TELEMETRY_DEGRADED'
  | 'PREPAID'
export type AssessmentTrigger = 'order' | 'amended' | 'reassess' | 'port' | 'seed'
/** Verification state machine (fraud-scoring §10). `manual_review` is the merchant's queue. */
export type VerificationState =
  | 'assessing'
  | 'voice_pending'
  | 'calling'
  | 'retry_wait'
  | 'exhausted'
  | 'advance_pending'
  | 'awaiting_payment'
  | 'paid'
  | 'expired'
  | 'manual_review'
  | 'approved'
  | 'rejected'
export type CallStatus = 'queued' | 'ringing' | 'answered' | 'confirmed' | 'declined' | 'no_answer' | 'failed'
export type WalletProvider = 'bkash' | 'nagad'
export type AdvanceStatus = 'initiated' | 'paid' | 'failed' | 'expired' | 'cancelled' | 'refunded'
export type AdvanceMode = 'delivery_charge' | 'percent' | 'manual'
export type CourierProvider = 'steadfast' | 'pathao' | 'redx'
export type ShipmentStatus = 'booked' | 'in_transit' | 'delivered' | 'returned' | 'cancelled'
export type BlacklistReasonCode = 'refused_delivery' | 'fake_order' | 'repeated_returns' | 'abusive' | 'payment_fraud' | 'other'
/** `expired`: past `blacklist_report_ttl_days` — no longer counts; the customer can be reported again. */
export type ReportStatus = 'active' | 'withdrawn' | 'rejected' | 'expired'

// ── assessments ──────────────────────────────────────────────────────────────────────────────

export interface Reason {
  code: ReasonCode
  points: number
  detail: string
}

/** Stored assessment (GET /assessments). `inputs` is the audit snapshot (no raw phone). */
export interface Assessment {
  id: ID
  order_id: ID
  contact_id: ID | null
  trigger: AssessmentTrigger
  model_version: string
  score: number
  decision: Decision
  decision_basis: DecisionBasis
  probability: number
  confidence: number
  reasons: Reason[]
  advance_fee_minor: number | null
  amount_minor: number
  currency: string
  inputs: AssessmentInputs
  settings_hash: string
  overridden_by: string | null
  override_decision: OverrideDecision | null
  override_reason: string | null
  overridden_at: Timestamp | null
  created_at: Timestamp
}

/** Input snapshot (fraud-scoring §6). Extra keys may appear; treat unknown ones as opaque. */
export interface AssessmentInputs {
  as_of: Timestamp
  phone_hmac: string
  network: { dnet_w: number; rnet_w: number; k_other_merchants: number; suppressed: boolean; participation: boolean }
  courier: { dc: number; rc: number; providers: Record<string, { delivered?: number; returned?: number; cached?: boolean; error?: string }> }
  local: { dl: number; rl: number }
  blacklist_reports: number
  velocity_24h: number
  /** Own and network orders from this phone inside `velocity_window_hours` (sola-core ≥ 0.2). */
  velocity?: { own: number; network: number; window_hours: number }
  order: {
    amount_minor: number
    currency: string
    prepaid: boolean
    first_order: boolean
    address_quality: number
    address_parser: string
    channel: string
    total_minor?: number
    delivery_charge_minor?: number
    /** bd-v1 parser verdict behind `address_quality`. */
    address?: AddressVerdict
  }
  derived: { D: number; R: number; alpha: number; beta: number; base: number; raw?: number; new_customer: boolean }
  settings_hash?: string
  settings_version?: number | null
  pepper_version?: number
  advance_fee?: { amount_minor: number; currency: string; mode: AdvanceMode }
  what_if?: Evidence
  [key: string]: unknown
}

/** How the bd-v1 address parser read the shipping address (inputs.order.address). */
export interface AddressVerdict {
  q: number
  parser: string
  district?: string
  district_resolved?: boolean
  /** field · gazetteer · brain */
  district_source?: string
  upazila_resolved?: boolean
  street_detail?: boolean
  landmark?: boolean
}

/** The contracts.Risk DTO, as returned inside a simulation. */
export interface RiskAssessment {
  assessment_id: ID
  order_id: ID
  model_version: string
  score: number
  decision: Decision
  decision_basis: DecisionBasis
  probability: number
  confidence: number
  reasons: Reason[]
  advance_fee?: { amount_minor: number; currency: string; mode: AdvanceMode }
  inputs?: AssessmentInputs
}

/** What-if evidence overrides for /simulate (replace the gathered inputs). */
export type Evidence = {
  dnet_w?: number
  rnet_w?: number
  dc?: number
  rc?: number
  dl?: number
  rl?: number
  b?: number
  v?: number
  q?: number
}

export interface Address {
  line1: string
  area?: string
  upazila?: string
  district?: string
  division?: string
  post_code?: string
  country?: string
}

export interface SimulateInput {
  phone?: string
  amount_minor: number
  total_minor?: number
  delivery_charge_minor?: number
  currency?: string
  district?: string
  address?: Address
  note?: string
  prepaid?: boolean
  channel?: string
  evidence?: Evidence
  /**
   * Settings to try (validated like a real settings change; credentials not allowed). They may narrow network
   * access but never widen it: `network_participation: true` has no effect for a workspace that does not share.
   */
  settings?: Partial<ShieldSettings>
}

export interface Simulation {
  assessment: RiskAssessment
  derived: {
    score: number
    decision: Decision
    decision_basis: DecisionBasis
    probability: number
    confidence: number
    reasons: Reason[]
    D: number
    R: number
    alpha: number
    beta: number
    base: number
    raw: number
    new_customer: boolean
  }
  advance_fee: { amount_minor: number; currency: string; mode: AdvanceMode } | null
  persisted: false
  settings_overrides?: Record<string, unknown>
}

export type AssessmentListParams = {
  limit?: number
  cursor?: string | null
  order_id?: ID
  decision?: Decision
  basis?: DecisionBasis
  min_score?: number
  max_score?: number
  /** RFC 3339 or YYYY-MM-DD. */
  from?: string
  to?: string
}

// ── verification ─────────────────────────────────────────────────────────────────────────────

export interface Verification {
  id: ID
  order_id: ID
  contact_id: ID | null
  assessment_id: ID
  decision: Decision
  state: VerificationState
  voice_attempts: number
  voice_attempt_base: number
  next_attempt_at: Timestamp | null
  review_reason: string | null
  advance_due_at: Timestamp | null
  advance_paid_at: Timestamp | null
  outcome_reason: string | null
  last_voice_outcome: 'confirmed' | 'declined' | 'no_answer' | 'unclear' | 'failed' | null
  version: number
  created_at: Timestamp
  updated_at: Timestamp
}

export interface VoiceCall {
  id: ID
  verification_id: ID
  order_id: ID
  attempt: number
  provider: string
  provider_call_id: string | null
  status: CallStatus
  outcome: string | null
  /** sola-brain VoiceScript: {turns, ssml, language}. */
  script: { turns?: string[]; ssml?: string; language?: string }
  dtmf: string | null
  transcript: string | null
  new_address: string | null
  duration_s: number | null
  polls: number
  started_at: Timestamp | null
  ended_at: Timestamp | null
  created_at: Timestamp
  updated_at: Timestamp
}

export interface AdvancePayment {
  id: ID
  verification_id: ID
  order_id: ID
  attempt: number
  provider: WalletProvider
  amount_minor: number
  currency: string
  mode: AdvanceMode
  provider_payment_id: string | null
  payment_url: string | null
  /** Customer-facing link (checkout advance page or shield's payment page). */
  link_url: string | null
  link_jti: ID | null
  status: AdvanceStatus
  trx_id: string | null
  failure_code: string | null
  paid_amount_minor: number | null
  /** Paid late / twice / wrong amount: held as a customer advance until the merchant reinstates or refunds. */
  unallocated: boolean
  expires_at: Timestamp
  paid_at: Timestamp | null
  refunded_at: Timestamp | null
  refund_ref: string | null
  /** Sum refunded so far (partial refunds); null until the first refund. */
  refunded_amount_minor?: number | null
  notified_at: Timestamp | null
  reminded_at: Timestamp | null
  created_at: Timestamp
  updated_at: Timestamp
}

export interface OverrideInput {
  decision: OverrideDecision
  /** 3–500 characters; stored in the audit log. */
  reason: string
  /** advance_fee only: explicit amount (mode "manual"). */
  amount_minor?: number
}

export interface RefundInput {
  reason: string
  /** Default: everything paid. */
  amount_minor?: number
}

// ── dispatch ─────────────────────────────────────────────────────────────────────────────────

export interface ShipmentEvent {
  status: ShipmentStatus
  courier_status: string
  at: Timestamp
  note?: string
  source: 'booking' | 'webhook' | 'poll' | 'manual' | 'seed'
}

export interface Shipment {
  id: ID
  order_id: ID
  attempt: number
  courier: CourierProvider
  merchant_ref: string
  consignment_id: string | null
  tracking_code: string | null
  status: ShipmentStatus
  courier_status: string | null
  cod_amount_minor: number
  delivery_fee_minor: number
  return_fee_minor: number
  cod_collected_minor: number | null
  cod_fee_minor: number | null
  currency: string
  events: ShipmentEvent[]
  return_reason: 'refused' | 'undeliverable' | null
  settlement_id: string | null
  settled_at: Timestamp | null
  source: 'auto' | 'manual' | 'seed'
  booked_by: string | null
  track_failures: number
  needs_attention: boolean
  last_tracked_at: Timestamp | null
  booked_at: Timestamp
  picked_up_at: Timestamp | null
  delivered_at: Timestamp | null
  returned_at: Timestamp | null
  cancelled_at: Timestamp | null
  created_at: Timestamp
  updated_at: Timestamp
}

export interface BookInput {
  order_id: ID
  /** Default: the default_courier setting. */
  courier?: CourierProvider
  weight_grams?: number
  note?: string
}

export interface SettlementInput {
  courier: CourierProvider
  settlement_id: string
  settled_at?: Timestamp
  bank_ref?: string
  parcels: { tracking_code: string; cod_fee_minor: number; delivery_fee_minor?: number }[]
}

export interface SettlementResult {
  settled: number
  skipped: string[]
  net_minor: number
  currency: string
}

export type ShipmentListParams = {
  limit?: number
  cursor?: string | null
  order_id?: ID
  status?: ShipmentStatus
  courier?: CourierProvider
  needs_attention?: boolean
}

// ── blacklist ────────────────────────────────────────────────────────────────────────────────

export interface BlacklistReport {
  id: ID
  order_id: ID | null
  contact_id: ID | null
  reason_code: BlacklistReasonCode
  note: string | null
  status: ReportStatus
  /** Only verified, unexpired reports count (evidence: the cited order was refused; or Sola trust & safety). */
  verified: boolean
  verified_at: Timestamp | null
  verified_by: string | null
  created_by: string | null
  expires_at: Timestamp
  withdrawn_at: Timestamp | null
  created_at: Timestamp
  updated_at: Timestamp
}

/** One of order_id (lets shield verify the report from the refusal), contact_id or phone. */
export interface ReportInput {
  order_id?: ID
  contact_id?: ID
  phone?: string
  reason_code: BlacklistReasonCode
  note?: string
}

// ── order view, stats, settings ─────────────────────────────────────────────────────────────

export interface OrderView {
  order_id: ID
  assessment: Assessment | null
  assessments: Assessment[]
  verification: Verification | null
  voice_calls: VoiceCall[]
  advance_payments: AdvancePayment[]
  shipments: Shipment[]
}

export interface Stats {
  from: Timestamp
  to: Timestamp
  currency: string
  assessed: number
  decisions: Record<Decision, number>
  decision_basis: Partial<Record<DecisionBasis, number>>
  avg_score: number
  delivered: number
  refused: number
  returned: number
  refusal_rate: number
  bands: { decision: Decision; finished: number; refused: number; refusal_rate: number; avg_probability: number }[]
  verification_states: Partial<Record<VerificationState, number>>
  voice_calls: Partial<Record<CallStatus, number>>
  advance_fees: {
    requested: number
    paid: number
    expired: number
    refunded: number
    unallocated: number
    collected_minor: number
    conversion_permil: number
  }
  shipments: Partial<Record<ShipmentStatus, number>>
  /** Σ refusal probability of orders shield stopped before dispatch. */
  prevented_rto: number
  return_cost_minor: number
  /** prevented_rto × return_cost_minor. */
  savings_estimate_minor: number
  return_fees_minor: number
  network_participation: boolean
}

/** Shield settings (fraud-scoring §4 + operational keys). All keys optional in a PUT (partial update). */
export interface ShieldSettings {
  prior_refusal_rate: number
  prior_strength: number
  local_weight: number
  half_life_days: number
  network_max_age_days: number
  min_merchants: number
  network_participation: boolean
  blacklist_points_per_report: number
  blacklist_points_cap: number
  blacklist_hard_rule_reports: number
  blacklist_evidence_window_days: number
  blacklist_report_ttl_days: number
  velocity_window_hours: number
  velocity_free_orders: number
  velocity_points_per_order: number
  velocity_points_cap: number
  high_value_threshold_minor: number
  high_value_new_points: number
  poor_address_threshold: number
  poor_address_points: number
  loyal_min_delivered: number
  loyal_points: number
  new_customer_evidence: number
  low_threshold: number
  high_threshold: number
  new_customer_policy: 'auto' | 'voice' | 'advance'
  advance_fee_mode: 'delivery_charge' | 'percent'
  default_delivery_charge_minor: number
  advance_fee_percent: number
  advance_fee_round_to_minor: number
  advance_fee_cap_minor: number
  advance_fee_ttl_hours: number
  advance_fee_reminder_hours: number
  advance_fee_expired_action: 'manual_review' | 'cancel'
  dispatch_sla_hours: number
  wallet_provider: WalletProvider
  wallet_providers_offered: WalletProvider[]
  advance_message: string
  send_advance_link: boolean
  voice_max_attempts: number
  voice_retry_interval_minutes: number
  voice_quiet_hours: { start: string; end: string }
  voice_exhausted_action: 'advance_fee' | 'manual_review' | 'cancel'
  voice_language: 'bn' | 'en'
  voice_result_poll_seconds: number
  voice_result_max_polls: number
  voice_max_duration_seconds: number
  telephony_provider: 'gateway'
  merchant_name: string
  timezone: string
  courier_history_providers: CourierProvider[]
  courier_history_timeout_ms: number
  courier_history_cache_ttl_hours: number
  address_brain_fallback: boolean
  default_courier: CourierProvider
  enabled_couriers: CourierProvider[]
  dispatch_on: 'booking' | 'pickup'
  default_parcel_weight_grams: number
  tracking_poll_minutes: number
  tracking_max_days: number
  tracking_max_failures: number
  courier_return_status: 'refused' | 'returned'
  savings_return_cost_minor: number
  /** Operator-only: a merchant PUT that changes it answers 403 `setting_operator_only` (SSRF guard). */
  webhook_base_url: string
}

/**
 * Write-only provider credentials; responses show masked values ("••••••••" — secrets of 16+ characters keep their
 * last 4, e.g. "••••••••3456"). `base_url` of any provider is operator-only (403 `setting_operator_only` from a
 * merchant PUT); a masked value sent back keeps the stored secret.
 */
export type ShieldCredentials = Partial<Record<CourierProvider | WalletProvider | 'gateway', Record<string, string>>>

export interface SettingsView {
  settings: ShieldSettings
  credentials: ShieldCredentials
  overridden_keys: string[]
}

export type SettingsPatch = Partial<ShieldSettings> & { credentials?: ShieldCredentials }

// ── public payment page ──────────────────────────────────────────────────────────────────────

export interface AdvanceView {
  order_number: string
  amount_minor: number
  currency: string
  status: 'awaiting_payment' | 'paid' | 'expired' | 'closed'
  providers: WalletProvider[]
  provider: WalletProvider
  expires_at: Timestamp
  merchant: string
  message: string
}

export interface PayStart {
  provider: WalletProvider
  /** Send the customer here (bKash / Nagad checkout). */
  redirect_url: string
  payment_id: string
}

type ListParams = { limit?: number; cursor?: string | null }

// ── API ──────────────────────────────────────────────────────────────────────────────────────

export const shield = {
  // assessments
  simulate: (c: SolaClient, input: SimulateInput, opts?: Opts) => c.post<Simulation>(`${API}/simulate`, input, opts),
  listAssessments: (c: SolaClient, params?: AssessmentListParams, opts?: Opts) => c.page<Assessment>(`${API}/assessments`, params, opts),
  getAssessment: (c: SolaClient, id: ID, opts?: Opts) => c.get<Assessment>(`${API}/assessments/${enc(id)}`, opts),
  /** Everything shield knows about an order (404 when shield never saw it). */
  getOrder: (c: SolaClient, orderId: ID, opts?: Opts) => c.get<OrderView>(`${API}/orders/${enc(orderId)}`, opts),
  reassess: (c: SolaClient, orderId: ID, opts?: Opts) => c.post<Assessment>(`${API}/orders/${enc(orderId)}/reassess`, undefined, opts),
  override: (c: SolaClient, orderId: ID, input: OverrideInput, opts?: Opts) =>
    c.post<Verification>(`${API}/orders/${enc(orderId)}/override`, input, { idempotencyKey: true, ...opts }),

  // verification
  /** A page of verifications plus `total`: the exact count of the state filter (e.g. the manual-review queue). */
  listVerifications: (c: SolaClient, params?: ListParams & { state?: VerificationState | VerificationState[] }, opts?: Opts) => {
    const { state, ...rest } = params ?? {}
    return c.page<Verification>(`${API}/verifications`, { ...rest, state: Array.isArray(state) ? state.join(',') : state }, opts) as Promise<
      Page<Verification> & { total: number }
    >
  },
  listVoiceCalls: (c: SolaClient, params?: ListParams & { order_id?: ID; status?: CallStatus }, opts?: Opts) =>
    c.page<VoiceCall>(`${API}/voice-calls`, params, opts),
  getVoiceCall: (c: SolaClient, id: ID, opts?: Opts) => c.get<VoiceCall>(`${API}/voice-calls/${enc(id)}`, opts),
  retryVoiceCall: (c: SolaClient, callId: ID, opts?: Opts) => c.post<Verification>(`${API}/voice-calls/${enc(callId)}/retry`, undefined, opts),
  retryOrderCall: (c: SolaClient, orderId: ID, opts?: Opts) => c.post<Verification>(`${API}/orders/${enc(orderId)}/retry-call`, undefined, opts),
  listAdvancePayments: (c: SolaClient, params?: ListParams & { order_id?: ID; status?: AdvanceStatus }, opts?: Opts) =>
    c.page<AdvancePayment>(`${API}/advance-payments`, params, opts),
  getAdvancePayment: (c: SolaClient, id: ID, opts?: Opts) => c.get<AdvancePayment>(`${API}/advance-payments/${enc(id)}`, opts),
  refundAdvance: (c: SolaClient, id: ID, input: RefundInput, opts?: Opts) =>
    c.post<AdvancePayment>(`${API}/advance-payments/${enc(id)}/refund`, input, { idempotencyKey: true, ...opts }),

  // dispatch
  listShipments: (c: SolaClient, params?: ShipmentListParams, opts?: Opts) => c.page<Shipment>(`${API}/shipments`, params, opts),
  getShipment: (c: SolaClient, id: ID, opts?: Opts) => c.get<Shipment>(`${API}/shipments/${enc(id)}`, opts),
  bookShipment: (c: SolaClient, input: BookInput, opts?: Opts) => c.post<Shipment>(`${API}/shipments`, input, { idempotencyKey: true, ...opts }),
  cancelShipment: (c: SolaClient, id: ID, reason?: string, opts?: Opts) =>
    c.post<Shipment>(`${API}/shipments/${enc(id)}/cancel`, reason ? { reason } : undefined, opts),
  refreshShipment: (c: SolaClient, id: ID, opts?: Opts) => c.post<Shipment>(`${API}/shipments/${enc(id)}/refresh`, undefined, opts),
  recordSettlement: (c: SolaClient, input: SettlementInput, opts?: Opts) =>
    c.post<SettlementResult>(`${API}/settlements`, input, { idempotencyKey: true, ...opts }),

  // blacklist
  listReports: (c: SolaClient, params?: ListParams & { status?: ReportStatus }, opts?: Opts) => c.page<BlacklistReport>(`${API}/blacklist`, params, opts),
  report: (c: SolaClient, input: ReportInput, opts?: Opts) => c.post<BlacklistReport>(`${API}/blacklist`, input, { idempotencyKey: true, ...opts }),
  withdrawReport: (c: SolaClient, id: ID, opts?: Opts) => c.post<BlacklistReport>(`${API}/blacklist/${enc(id)}/withdraw`, undefined, opts),

  // stats & settings
  stats: (c: SolaClient, params?: { from?: string; to?: string }, opts?: Opts) => c.get<Stats>(`${API}/stats`, { ...opts, query: params }),
  getSettings: (c: SolaClient, opts?: Opts) => c.get<SettingsView>(`${API}/settings`, opts),
  /** Partial update; send masked secrets back unchanged to keep them, null to remove a tenant override. */
  updateSettings: (c: SolaClient, patch: SettingsPatch, opts?: Opts) => c.put<SettingsView>(`${API}/settings`, patch, opts),

  // public payment page (no credentials)
  getAdvance: (c: SolaClient, token: string, opts?: PublicOpts) => c.get<AdvanceView>(`${PUB}/advance/${enc(token)}`, { ...opts, auth: false }),
  payAdvance: (c: SolaClient, token: string, input: { provider: WalletProvider; return_url?: string }, opts?: PublicOpts) =>
    c.post<PayStart>(`${PUB}/advance/${enc(token)}/pay`, input, { idempotencyKey: true, ...opts, auth: false }),
}

export type ShieldApi = typeof shield

/** Query keys, so invalidation stays consistent across apps. */
export const shieldKeys = {
  all: ['shield'] as const,
  assessments: (params?: AssessmentListParams) => ['shield', 'assessments', params ?? {}] as const,
  assessment: (id: ID) => ['shield', 'assessment', id] as const,
  order: (orderId: ID) => ['shield', 'order', orderId] as const,
  verifications: (state?: VerificationState | VerificationState[]) => ['shield', 'verifications', state ?? 'all'] as const,
  voiceCalls: (params?: object) => ['shield', 'voice-calls', params ?? {}] as const,
  advancePayments: (params?: object) => ['shield', 'advance-payments', params ?? {}] as const,
  shipments: (params?: ShipmentListParams) => ['shield', 'shipments', params ?? {}] as const,
  reports: (status?: ReportStatus) => ['shield', 'blacklist', status ?? 'all'] as const,
  stats: (params?: { from?: string; to?: string }) => ['shield', 'stats', params ?? {}] as const,
  settings: () => ['shield', 'settings'] as const,
  advance: (token: string) => ['shield', 'advance', token] as const,
}

// ── helpers ──────────────────────────────────────────────────────────────────────────────────

/** Score band for colouring (thresholds default 30 / 70; pass the tenant's when known). */
export function riskBand(score: number, low = 30, high = 70): 'low' | 'medium' | 'high' {
  return score < low ? 'low' : score < high ? 'medium' : 'high'
}

/** Order statuses in which shield still acts before dispatch (override allowed). */
export const VERIFICATION_STATUSES: readonly OrderStatus[] = ['pending_verification', 'voice_confirming', 'advance_required']

/** Shipment statuses that will not change any more. */
export function isFinalShipment(s: ShipmentStatus): boolean {
  return s === 'delivered' || s === 'returned' || s === 'cancelled'
}

export type { Page }
