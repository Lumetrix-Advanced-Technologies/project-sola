/**
 * shield — COD risk scoring (Shield Risk Score v2), verification (voice call / advance fee), courier dispatch
 * and the Owletly network blacklist.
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
 *     checkout `advance_fee` link token (or shield's own `sa1.` token). Since 2026-12-02 (ADR-0021 step 4) the
 *     advance is collected through online payments (`rail: 'payments'`): `payAdvance` opens (or resumes) a payments
 *     attempt and returns its `next_action` (the provider's page — bKash in Bangladesh — or the simulator's TEST
 *     page); the payer comes back through payments' return page and shield's `…/advance/{token}/return`, which reads
 *     the verified attempt and redirects to `return_url?payment=paid|failed|pending|unallocated` (a hint: poll
 *     `getAdvance`). Advances requested before the move finish on the deprecated wallet kind (`rail: 'wallet'`).
 *     `disclosures` (Bangladesh) must be shown before the pay buttons, Bangla first (DCOG 2021; not removable).
 *
 * Money is `<name>_minor` (integer paisa) + `currency` (BDT). Scores are 0–100; `probability`/`confidence` are
 * floats. Lists are cursor-paginated (`?limit=` 50 default, 200 max). Times are RFC 3339.
 */
import type { RequestOptions, OwletlyClient } from '../client'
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
/**
 * Binding reason codes (fraud-scoring §5). Localise the UI by `code`; `detail` is an English template. `DEVICE_REUSE`
 * is srs-2.1's (ADR-0031): only in a workspace with `shield.device_reuse` on, whose assessments say `model_version`
 * "srs-2.1".
 */
export type ReasonCode =
  | 'BLACKLISTED'
  | 'VELOCITY'
  | 'DEVICE_REUSE'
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
/** Providers of advance fees in Bangladesh (payments rail: bKash and Nagad, both first-class since 2026-12-02; the shopper chooses). */
export type WalletProvider = 'bkash' | 'nagad'
/** `payments`: collected through online payments (since 2026-12-02); `wallet`: the deprecated wallet kind (in flight). */
export type AdvanceRail = 'payments' | 'wallet'
export type AdvanceStatus = 'initiated' | 'paid' | 'failed' | 'expired' | 'cancelled' | 'refunded'
/**
 * What an advance asks for: the delivery charge, a share of the order, an amount a teammate set (override), or
 * `prepayment` — the whole amount due of an order the customer chose to prepay by wallet (legacy `collect_prepayment`,
 * off by default since ADR-0021; shield migration 0005).
 */
export type AdvanceMode = 'delivery_charge' | 'percent' | 'manual' | 'prepayment'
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
  /** The SRS-2 adjustments only (fraud-scoring §5): empty when delivery history alone drove the score; read `summary`. */
  reasons: Reason[]
  /**
   * One or two merchant sentences explaining the decision (English): the delivery history behind the score in whole
   * parcels, the estimated refusal risk and any adjustment or policy. Always set by owletly-core ≥ 0.7; optional for
   * older servers.
   */
  summary?: string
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
  /** Own and network orders from this phone inside `velocity_window_hours` (owletly-core ≥ 0.2). */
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
  /**
   * srs-2.1's device signal (fraud-scoring §3.8, owletly-core ≥ beta D6): counts only, never the device pseudonym.
   * `enabled` false where `shield.device_reuse` is off.
   */
  device?: {
    enabled: boolean
    recorded: boolean
    other_phones: number
    own_phones: number
    k_other_merchants: number
    suppressed: boolean
    window_hours: number
  }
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
  /** srs-2.1: the order's device placed orders with this many other phone numbers (scores DEVICE_REUSE in the what-if). */
  device_phones?: number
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
  /** owletly-brain VoiceScript: {turns, ssml, language}. */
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

/** A call staff placed themselves, marked from the manual queue (`markCalled`; D-1683: automated voice is off by default). */
export type ManualCallResult = 'confirmed' | 'declined' | 'no_answer'

/** A customer's number ready to dial, normalised on the server (the rule shield uses everywhere). */
export interface CallNumber {
  /** E.164 (`+8801711000000`); empty when the order has no callable number. */
  phone: string
  /** As dialled in the country (Bangladesh `01711000000`). */
  phone_local: string
  /** `tel:+880…`; empty without a callable number. */
  tel_url: string
}

/** A row of `listVerifications` with `include: 'call'`: a verification in manual review carries the number to call. */
export interface VerificationWithCall extends Verification {
  /** Absent when the order has no callable number, its personal data was erased, or it is outside your branches. */
  call?: CallNumber
}

/** `GET /v1/shield/orders/{id}/call-script`: what staff need to call the customer themselves. */
export interface CallScript extends CallNumber {
  order_id: ID
  language: 'bn' | 'en'
  /** owletly-brain's call script (`/v1/voice/script`, the automated call's), read aloud in order. */
  turns: Array<{ id?: string; text: string }>
}

/** `GET /v1/shield/network-notice`: the shopper fraud-check notice (D-1686) and the WooCommerce snippet. */
export interface NetworkNotice {
  /** The version the shopper pages show. */
  shown_version: string
  /** The version Owletly's team recorded as current ('' none): only orders taken under it are shared. */
  recorded_version: string
  current: boolean
  /** This workspace contributes to the network now (participation and a current notice). */
  sharing: boolean
  share_woocommerce: boolean
  heading: { en: string; bn: string }
  text: { en: string; bn: string }
  privacy_url: string
  /** PHP for the merchant's WooCommerce checkout; install it before turning on `network_share_woocommerce`. */
  woocommerce_snippet: string
}

export interface AdvancePayment {
  id: ID
  verification_id: ID
  order_id: ID
  attempt: number
  /** Added 2026-12-02. */
  rail?: AdvanceRail
  /**
   * The payments provider the shopper chose, or the wallet (legacy rail). '' on the payments rail until the shopper
   * chooses; `sslcommerz` for the Bangladesh card contingency (BUG-1052: typed as a wallet, although shield migration
   * 0006 stores any payments provider name on that rail).
   */
  provider: AdvanceProvider | ''
  /** The payments attempt holding (or last trying to collect) the money (payments rail). Added 2026-12-02. */
  payment_attempt_id?: ID | null
  /**
   * Refund clock: the money must go back to the shopper by then (order cancelled after paying, late or duplicate
   * payment; Bangladesh: DCOG 2021 ৩.৫.১). Cleared once refunded or applied. Added 2026-12-02.
   */
  refund_due_at?: Timestamp | null
  refund_due_reason?: string | null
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
  /**
   * Why the money still held can only go back to the shopper outside Owletly: refund it from the provider's merchant
   * panel, then record it (`recordAdvanceRefund`) and in Books. Absent when Owletly refunds it (`refundAdvance`) or
   * nothing is held. Response-only; added 2026-12-18 (BUG-1021).
   */
  refund_outside?: AdvanceRefundOutside
}

/**
 * `no_online_payment`: paid without an Owletly payment (the demo seed's history); `refund_window_closed`: bKash
 * refunds a payment only within 60 days (on both rails); `wallet_rest`: what a partial refund left on the deprecated
 * wallet rail; `no_refund_api`: the deprecated wallet rail's provider has no refund call (Nagad; added 2026-12-19);
 * `refund_outcome_unknown`: the deprecated wallet rail sent the refund to bKash and lost its answer, so bKash may
 * already have refunded the shopper and Owletly never sends it again: look in the bKash merchant panel FIRST, then
 * record the refund found or made there (added 2026-12-22, BUG-1092).
 */
export type AdvanceRefundOutside = 'no_online_payment' | 'refund_window_closed' | 'wallet_rest' | 'no_refund_api' | 'refund_outcome_unknown'

export interface OverrideInput {
  decision: OverrideDecision
  /** 3–500 characters; stored in the audit log. */
  reason: string
  /** advance_fee only: explicit amount (mode "manual"). */
  amount_minor?: number
}

/**
 * Refunds go back to the original payment only (never store credit). Errors: 409 `refund_in_progress`,
 * 422 `refund_window_closed` (bKash refunds only within 60 days of the payment: refund outside Owletly),
 * 422 `refund_outside_owletly` (Nagad has no refund API, or the advance has no online payment behind it: the demo seed's
 * history, since 2026-12-12; on the deprecated wallet rail also Nagad and the rest after a partial refund, since
 * 2026-12-19, and a bKash refund whose answer was lost, since 2026-12-22: `refund_outside` says which; refund it
 * outside Owletly, or find it there, then `recordAdvanceRefund`), 422 `insufficient_provider_balance` (the bKash merchant
 * account's collection balance is too low: add funds, then refund again; since 2026-12-12), 422 `refund_failed`.
 */
export interface RefundInput {
  reason: string
  /** Default: everything still held. */
  amount_minor?: number
}

/**
 * Records a refund the merchant made outside Owletly, of an advance Owletly cannot refund (`refund_outside` set). The
 * advance's refunded amount grows; once nothing is held its refund clock and overdue alert stop. Books does not see the
 * money move: record the refund there too. Errors: 409 `refund_through_owletly` (Owletly refunds this advance: use
 * `refundAdvance`), 409 `not_refundable` (nothing held), 409 `refund_in_progress`, 400 for the fields. Added 2026-12-18
 * (BUG-1021).
 */
export interface RecordRefundInput {
  /** Default: everything still held. */
  amount_minor?: number
  /** The refund's transaction id at the provider (3–100 characters). */
  reference: string
  /** 3–500 characters; stored in the audit log. */
  reason: string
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
  /** Only verified, unexpired reports count (evidence: the cited order was refused; or Owletly trust & safety). */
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
  /** The workspace's currency: the money figures below (`return_cost_minor`, `savings_estimate_minor`) are in it (BUG-1048). */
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

/**
 * A calibration snapshot (fraud-scoring §9, beta D6): how well the refusal probabilities matched what happened, over
 * the orders that finished in the trailing window (prepaid and seeded ones left out). A metric is null when undefined
 * (no labelled order; Brier skill and AUC need both outcomes). Aggregates only.
 */
export interface CalibrationReport {
  /** YYYY-MM-DD (UTC); '' for the network's combined report. */
  day: string
  window_start: Timestamp
  window_end: Timestamp
  computed_at: Timestamp
  /** A combined report: the workspaces it adds up. */
  workspaces?: number
  labelled: number
  refused: number
  base_rate: number | null
  mean_p: number | null
  brier: number | null
  /** μ(1 − μ): the Brier score of always predicting the observed rate. */
  reference: number | null
  /** 1 − brier / reference: above 0 beats the constant predictor. */
  brier_skill: number | null
  log_loss: number | null
  ece: number | null
  auc: number | null
  min_labels: number
  /** At least `min_labels` labelled orders: the evidence a change of the scoring weights needs. */
  ready: boolean
  /** Ten equal-width bins of p (the reliability diagram) with Wilson 95 % intervals. */
  bins: CalibrationBin[]
  /** Per decision (auto_approve, voice_confirm, advance_fee). */
  bands: CalibrationGroup[]
  /** Per model version (srs-2, srs-2.1). */
  models: CalibrationGroup[]
}

export interface CalibrationBin {
  lower: number
  upper: number
  labelled: number
  refused: number
  mean_p: number | null
  observed: number | null
  low: number | null
  high: number | null
}

export interface CalibrationGroup {
  key: string
  labelled: number
  refused: number
  mean_p: number | null
  observed: number | null
  brier: number | null
}

/** GET /v1/shield/calibration: the latest snapshot (null before the first) and the earlier days, newest first. */
export interface CalibrationView {
  latest: CalibrationReport | null
  history: Array<{ day: string; labelled: number; brier: number | null; brier_skill: number | null; ece: number | null }>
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
  /** Your own WooCommerce shop shows the fraud-check notice snippet (`networkNotice`), so its orders may be shared. */
  network_share_woocommerce?: boolean
  /** Platform-wide (read-only here): the shopper notice version recorded as current; '' = nothing is shared (D-1686). */
  network_notice_version?: string
  blacklist_points_per_report: number
  blacklist_points_cap: number
  blacklist_hard_rule_reports: number
  blacklist_evidence_window_days: number
  blacklist_report_ttl_days: number
  velocity_window_hours: number
  velocity_free_orders: number
  velocity_points_per_order: number
  velocity_points_cap: number
  /** srs-2.1 DEVICE_REUSE (scored only with `shield.device_reuse` on): window ≤ 720 h, k ≥ 2, points, cap. */
  device_reuse_window_hours?: number
  device_reuse_min_phones?: number
  device_reuse_points_per_phone?: number
  device_reuse_points_cap?: number
  /** Calibration snapshots (fraud-scoring §9): trailing window, labels before a snapshot is ready. */
  calibration_window_days?: number
  calibration_min_labels?: number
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
  // advance-fee rules (added 2026-12-02; Bangladesh bounds per kb/legal/bangladesh-payments-and-bkash.md §5, see
  // getCompliance; out-of-range writes answer 400 `out_of_legal_range` for a Bangladeshi workspace)
  /** Refund a cancelled order's advance automatically, in full, to the original payment (default true). */
  advance_refund_on_cancel?: boolean
  /** Bangladesh: 1–10 (DCOG ৩.৫.১), default 3 (Bangladesh Bank 2023, as reported). */
  advance_refund_due_days?: number
  /** Bangladesh: ≤ 72 (DCOG ৩.৪.৪). */
  advance_refund_force_majeure_hours?: number
  /** bKash refunds only within 60 days of the payment. */
  advance_refund_window_days?: number
  /** Off: advances are capped at `advance_fee_cap_percent_not_ready` % of the goods value (DCOG ৩.২.১০). */
  advance_fee_goods_ready_to_ship?: boolean
  /** Bangladesh: ≤ 10. */
  advance_fee_cap_percent_not_ready?: number
  merchant_identity_type?: '' | 'trade_licence' | 'tin' | 'bin' | 'vat_enlistment' | 'ubid' | 'dbid' | 'pra'
  merchant_identity_number?: string
  complaint_contact?: string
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

/** A workspace cannot set the platform-wide `network_notice_version` (400 `global_only`). */
export type SettingsPatch = Partial<Omit<ShieldSettings, 'network_notice_version'>> & { credentials?: ShieldCredentials }

// ── public payment page ──────────────────────────────────────────────────────────────────────

/** One statement the advance page shows before payment (Bangla governs; Bangladesh only, not removable). */
export interface AdvanceDisclosure {
  key: 'seller' | 'advance_covers' | 'delivery_time' | 'refund' | 'refusal' | 'consent' | 'complaints' | (string & {})
  bn: string
  en: string
  /** The KB section and the rule it implements. */
  source: string
  /** The wording depends on an open counsel question (show it; it is the conservative reading). */
  needs_counsel?: boolean
}

export interface AdvanceNextAction {
  type: 'redirect' | 'none'
  /** The provider's page (bKash) or the simulator's TEST page. */
  url?: string
}

export interface AdvanceView {
  order_number: string
  amount_minor: number
  currency: string
  status: 'awaiting_payment' | 'paid' | 'expired' | 'closed'
  /**
   * Payments rail: the workspace's usable payments providers, default first (Bangladesh: bkash; plus `sslcommerz` while
   * the card contingency is on and the shop's details and policies are complete, BUG-0600, see `provider_options`;
   * elsewhere e.g. `stripe`). Typed as wallets until BUG-0590.
   */
  providers: AdvanceProvider[]
  /** The provider the page preselects (the chosen one once paid); '' when the workspace has no usable provider. */
  provider: AdvanceProvider | ''
  expires_at: Timestamp
  merchant: string
  message: string
  // added 2026-12-02 (payments rail)
  rail?: AdvanceRail
  /** An open payments attempt the payer can resume (send them to `url`); absent = call `payAdvance`. */
  next_action?: AdvanceNextAction
  attempt_status?: string
  /** Why the last attempt failed (e.g. `insufficient_balance`, `payment_expired`); the payer may try again. */
  failure_code?: string
  country?: string
  /** Bangladesh: show before the pay buttons, Bangla first. Empty elsewhere. */
  disclosures?: AdvanceDisclosure[]
  /**
   * The pay buttons: `providers` with their labels and refund mode, default first. While the operator's Bangladesh
   * card contingency is on (and the shop has connected its own SSLCommerz store) `providers` / `provider_options`
   * also carry `sslcommerz` — label "Card (Visa / Mastercard)" with a `note` saying the shop is paid directly. From
   * 2026-12-02 (`note` from 2026-12-03).
   */
  provider_options?: AdvanceProviderOption[]
}

/**
 * The provider of an advance payment: any usable payments provider of the workspace. Bangladesh: a wallet, or the card
 * contingency's SSLCommerz store (from 2026-12-03); elsewhere e.g. `stripe` (shield lists every usable provider of the
 * workspace, with no country filter; BUG-1053). Open-ended so a new payments provider type-checks; label it from
 * `AdvanceView.provider_options`.
 */
export type AdvanceProvider = WalletProvider | 'sslcommerz' | 'stripe' | (string & {})

/** One pay button of the advance page. */
export interface AdvanceProviderOption {
  name: AdvanceProvider
  label: string
  label_bn: string
  /** `api` (Owletly sends the refund) or `manual` (Nagad: the shop refunds in its Nagad merchant panel). */
  refund_mode?: 'api' | 'manual'
  /** Who the shopper pays, when the provider's page carries a gateway's brand (SSLCommerz). From 2026-12-03. */
  note?: string
  note_bn?: string
}

export interface PayStart {
  /** The provider the attempt was opened on (`sslcommerz` for the card contingency, `stripe` outside Bangladesh). */
  provider: AdvanceProvider
  /** Send the customer here (the provider's page, or the simulator's TEST page). */
  redirect_url: string
  /** The payments attempt id (payments rail) or the wallet payment id (legacy). */
  payment_id: string
  // added 2026-12-02
  rail?: AdvanceRail
  attempt_id?: ID
  next_action?: AdvanceNextAction
}

// ── compliance (GET /v1/shield/compliance) ──────────────────────────────────────────────────

/** One advance-fee rule of the workspace's country (research, NOT reviewed by counsel: never legal advice). */
export interface ComplianceRule {
  /** A1…A19 of kb/legal/bangladesh-payments-and-bkash.md §5. */
  id: string
  rule: string
  enforcement: 'invariant' | 'default' | 'validation' | 'clamp' | 'ui_copy' | 'note'
  settings?: string[]
  value?: unknown
  source: string
  citation: string
  url?: string
  accessed_on: string
  /** P primary · S secondary · W weak · C conflicting. */
  confidence: 'P' | 'S' | 'W' | 'C'
  needs_counsel: boolean
  counsel_question?: string
  /** Always false until counsel confirms. */
  verified_by_advisor: boolean
  note?: string
}

export interface ComplianceView {
  country: string
  /** false: no advance-fee rules are encoded for this country (country-locked). */
  applies: boolean
  status: 'research_not_reviewed_by_counsel'
  source: string
  rules: ComplianceRule[]
  /** Current settings that may conflict with a rule (never blocking). */
  warnings: { rule_id: string; setting: string; message: string }[]
  disclaimer: string
}

type ListParams = { limit?: number; cursor?: string | null }

// ── API ──────────────────────────────────────────────────────────────────────────────────────

export const shield = {
  // assessments
  simulate: (c: OwletlyClient, input: SimulateInput, opts?: Opts) => c.post<Simulation>(`${API}/simulate`, input, opts),
  listAssessments: (c: OwletlyClient, params?: AssessmentListParams, opts?: Opts) => c.page<Assessment>(`${API}/assessments`, params, opts),
  getAssessment: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Assessment>(`${API}/assessments/${enc(id)}`, opts),
  /** Everything shield knows about an order (404 when shield never saw it). */
  getOrder: (c: OwletlyClient, orderId: ID, opts?: Opts) => c.get<OrderView>(`${API}/orders/${enc(orderId)}`, opts),
  reassess: (c: OwletlyClient, orderId: ID, opts?: Opts) => c.post<Assessment>(`${API}/orders/${enc(orderId)}/reassess`, undefined, opts),
  override: (c: OwletlyClient, orderId: ID, input: OverrideInput, opts?: Opts) =>
    c.post<Verification>(`${API}/orders/${enc(orderId)}/override`, input, { idempotencyKey: true, ...opts }),

  // verification
  /**
   * A page of verifications plus `total`: the exact count of the state filter (e.g. the manual-review queue). With
   * `include: 'call'` each row in manual review carries the customer's number to call, normalised on the server.
   */
  listVerifications: (
    c: OwletlyClient,
    params?: ListParams & { state?: VerificationState | VerificationState[]; include?: 'call' },
    opts?: Opts,
  ) => {
    const { state, ...rest } = params ?? {}
    return c.page<VerificationWithCall>(`${API}/verifications`, { ...rest, state: Array.isArray(state) ? state.join(',') : state }, opts) as Promise<
      Page<VerificationWithCall> & { total: number }
    >
  },
  listVoiceCalls: (c: OwletlyClient, params?: ListParams & { order_id?: ID; status?: CallStatus }, opts?: Opts) =>
    c.page<VoiceCall>(`${API}/voice-calls`, params, opts),
  getVoiceCall: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<VoiceCall>(`${API}/voice-calls/${enc(id)}`, opts),
  retryVoiceCall: (c: OwletlyClient, callId: ID, opts?: Opts) => c.post<Verification>(`${API}/voice-calls/${enc(callId)}/retry`, undefined, opts),
  retryOrderCall: (c: OwletlyClient, orderId: ID, opts?: Opts) => c.post<Verification>(`${API}/orders/${enc(orderId)}/retry-call`, undefined, opts),
  /**
   * Records a call staff made themselves (provider `manual`) and applies its result as an automated call's: confirmed
   * approves, declined cancels, no answer keeps the order in the queue until `voice_max_attempts`. Needs
   * `shield.verification.manage`. `attempt` is the attempt being marked (the verification's `voice_attempts + 1`), so a
   * repeat of the same mark is refused with 409 `attempt_already_marked` instead of counting another unanswered call;
   * the request also carries an Idempotency-Key. 409 `not_voice_confirming` / `call_in_progress` / `not_callable`.
   */
  markCalled: (c: OwletlyClient, orderId: ID, input: { result: ManualCallResult; attempt: number; note?: string }, opts?: Opts) =>
    c.post<Verification>(`${API}/orders/${enc(orderId)}/manual-call`, input, { idempotencyKey: true, ...opts }),
  /** The customer's normalised number and the Bangla call script (`language` default `bn`). */
  callScript: (c: OwletlyClient, orderId: ID, params?: { language?: 'bn' | 'en' }, opts?: Opts) =>
    c.get<CallScript>(`${API}/orders/${enc(orderId)}/call-script`, { ...opts, query: params }),
  /** The shopper fraud-check notice, whether it is current, and the WooCommerce snippet (D-1686). */
  networkNotice: (c: OwletlyClient, opts?: Opts) => c.get<NetworkNotice>(`${API}/network-notice`, opts),
  listAdvancePayments: (c: OwletlyClient, params?: ListParams & { order_id?: ID; status?: AdvanceStatus }, opts?: Opts) =>
    c.page<AdvancePayment>(`${API}/advance-payments`, params, opts),
  getAdvancePayment: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<AdvancePayment>(`${API}/advance-payments/${enc(id)}`, opts),
  refundAdvance: (c: OwletlyClient, id: ID, input: RefundInput, opts?: Opts) =>
    c.post<AdvancePayment>(`${API}/advance-payments/${enc(id)}/refund`, input, { idempotencyKey: true, ...opts }),
  recordAdvanceRefund: (c: OwletlyClient, id: ID, input: RecordRefundInput, opts?: Opts) =>
    c.post<AdvancePayment>(`${API}/advance-payments/${enc(id)}/record-refund`, input, { idempotencyKey: true, ...opts }),

  // dispatch
  listShipments: (c: OwletlyClient, params?: ShipmentListParams, opts?: Opts) => c.page<Shipment>(`${API}/shipments`, params, opts),
  getShipment: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Shipment>(`${API}/shipments/${enc(id)}`, opts),
  bookShipment: (c: OwletlyClient, input: BookInput, opts?: Opts) => c.post<Shipment>(`${API}/shipments`, input, { idempotencyKey: true, ...opts }),
  cancelShipment: (c: OwletlyClient, id: ID, reason?: string, opts?: Opts) =>
    c.post<Shipment>(`${API}/shipments/${enc(id)}/cancel`, reason ? { reason } : undefined, opts),
  refreshShipment: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<Shipment>(`${API}/shipments/${enc(id)}/refresh`, undefined, opts),
  recordSettlement: (c: OwletlyClient, input: SettlementInput, opts?: Opts) =>
    c.post<SettlementResult>(`${API}/settlements`, input, { idempotencyKey: true, ...opts }),

  // blacklist
  listReports: (c: OwletlyClient, params?: ListParams & { status?: ReportStatus }, opts?: Opts) => c.page<BlacklistReport>(`${API}/blacklist`, params, opts),
  report: (c: OwletlyClient, input: ReportInput, opts?: Opts) => c.post<BlacklistReport>(`${API}/blacklist`, input, { idempotencyKey: true, ...opts }),
  withdrawReport: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<BlacklistReport>(`${API}/blacklist/${enc(id)}/withdraw`, undefined, opts),

  // stats & settings
  stats: (c: OwletlyClient, params?: { from?: string; to?: string }, opts?: Opts) => c.get<Stats>(`${API}/stats`, { ...opts, query: params }),
  /** The workspace's calibration (beta D6): the latest daily snapshot and up to `history` (0–366, default 30) earlier days. */
  calibration: (c: OwletlyClient, params?: { history?: number }, opts?: Opts) => c.get<CalibrationView>(`${API}/calibration`, { ...opts, query: params }),
  getSettings: (c: OwletlyClient, opts?: Opts) => c.get<SettingsView>(`${API}/settings`, opts),
  /** Partial update; send masked secrets back unchanged to keep them, null to remove a tenant override. */
  updateSettings: (c: OwletlyClient, patch: SettingsPatch, opts?: Opts) => c.put<SettingsView>(`${API}/settings`, patch, opts),
  /** The advance-fee rules of the workspace's country with sources, counsel status and warnings (2026-12-02). */
  getCompliance: (c: OwletlyClient, opts?: Opts) => c.get<ComplianceView>(`${API}/compliance`, opts),

  // public payment page (no credentials)
  getAdvance: (c: OwletlyClient, token: string, opts?: PublicOpts) => c.get<AdvanceView>(`${PUB}/advance/${enc(token)}`, { ...opts, auth: false }),
  /**
   * Opens (or resumes) the payment; `provider` defaults to the workspace's default (Bangladesh: bkash). 409
   * `advance_amount_changed` {amount_minor, currency, payment_url?}: the order owes less than this advance asked (a
   * payment was recorded since the link was sent), so shield replaced it with an advance for what is due, whose link is
   * `payment_url`: open that link. With checkout it superseded the link `token` came from, which now answers 404
   * `link_revoked`; only shield's own `sa1.` tokens follow the order's latest advance. 409 `payment_closed`: nothing is
   * left to pay in advance, or it was paid or closed meanwhile (BUG-1011, 2026-12-18). 422 `consent_required`: the shop
   * publishes terms, refund or privacy policies and the payer has not agreed to the versions published now: record it
   * first with checkout's `consent` (BUG-0600).
   */
  payAdvance: (c: OwletlyClient, token: string, input: { provider?: AdvanceProvider; return_url?: string }, opts?: PublicOpts) =>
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
  calibration: () => ['shield', 'calibration'] as const,
  settings: () => ['shield', 'settings'] as const,
  compliance: () => ['shield', 'compliance'] as const,
  callScript: (orderId: ID, language = 'bn') => ['shield', 'call-script', orderId, language] as const,
  networkNotice: () => ['shield', 'network-notice'] as const,
  advance: (token: string) => ['shield', 'advance', token] as const,
}

// ── helpers ──────────────────────────────────────────────────────────────────────────────────

/**
 * What a calibration snapshot says, in one word for the screens (beta D6, fraud-scoring §9): `none` before any labelled
 * order, `gathering` below `min_labels` (the figures are shown but no weight may change on them), then `skilled` when
 * the Brier skill is above 0 (the probabilities beat always predicting the observed rate) or `unskilled` otherwise.
 */
export type CalibrationVerdict = 'none' | 'gathering' | 'skilled' | 'unskilled'

export function calibrationVerdict(r: Pick<CalibrationReport, 'labelled' | 'ready' | 'brier_skill'> | null | undefined): CalibrationVerdict {
  if (!r || r.labelled === 0) return 'none'
  if (!r.ready) return 'gathering'
  return r.brier_skill !== null && r.brier_skill > 0 ? 'skilled' : 'unskilled'
}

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
