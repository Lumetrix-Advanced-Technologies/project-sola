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
import type { Address, AddressVerdict, AdvanceMode, AdvancePayment, AdvanceStatus, AdvanceView, Assessment, BlacklistReport, BookInput, CalibrationReport, CalibrationView, CallNumber, CallStatus, ComplianceView, Decision, NetworkNotice, OrderView, OverrideInput, PayStart, Reason, RecordRefundInput, RefundInput, ReportInput, RiskAssessment, SettlementInput, SettlementResult, Shipment, ShipmentStatus, Stats, Verification, VerificationState, VoiceCall } from '../generated/shield.generated'
export type * from '../generated/shield.generated'

type Opts = Omit<RequestOptions, 'body' | 'query'>
type PublicOpts = Omit<Opts, 'auth'>

const enc = encodeURIComponent
const API = '/v1/shield'
const PUB = '/public/v1/shield'
export type OverrideDecision = Decision | 'cancel'
export type DecisionBasis = 'score' | 'prepaid' | 'new_customer_policy' | 'blacklist_rule'
export type AssessmentTrigger = 'order' | 'amended' | 'reassess' | 'port' | 'seed'
/** Providers of advance fees in Bangladesh (payments rail: bKash and Nagad, both first-class since 2026-12-02; the shopper chooses). */
export type WalletProvider = 'bkash' | 'nagad'
/** `payments`: collected through online payments (since 2026-12-02); `wallet`: the deprecated wallet kind (in flight). */
export type AdvanceRail = 'payments' | 'wallet'
export type CourierProvider = 'steadfast' | 'pathao' | 'redx'
export type BlacklistReasonCode = 'refused_delivery' | 'fake_order' | 'repeated_returns' | 'abusive' | 'payment_fraud' | 'other'
/** `expired`: past `blacklist_report_ttl_days` — no longer counts; the customer can be reported again. */
export type ReportStatus = 'active' | 'withdrawn' | 'rejected' | 'expired'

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

/** A call staff placed themselves, marked from the manual queue (`markCalled`; D-1683: automated voice is off by default). */
export type ManualCallResult = 'confirmed' | 'declined' | 'no_answer'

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

/**
 * `no_online_payment`: paid without an Owletly payment (the demo seed's history); `refund_window_closed`: bKash
 * refunds a payment only within 60 days (on both rails); `wallet_rest`: what a partial refund left on the deprecated
 * wallet rail; `no_refund_api`: the deprecated wallet rail's provider has no refund call (Nagad; added 2026-12-19);
 * `refund_outcome_unknown`: the deprecated wallet rail sent the refund to bKash and lost its answer, so bKash may
 * already have refunded the shopper and Owletly never sends it again: look in the bKash merchant panel FIRST, then
 * record the refund found or made there (added 2026-12-22, BUG-1092).
 */
export type AdvanceRefundOutside = 'no_online_payment' | 'refund_window_closed' | 'wallet_rest' | 'no_refund_api' | 'refund_outcome_unknown'

export type ShipmentListParams = {
  limit?: number
  cursor?: string | null
  order_id?: ID
  status?: ShipmentStatus
  courier?: CourierProvider
  needs_attention?: boolean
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

/**
 * The provider of an advance payment: any usable payments provider of the workspace. Bangladesh: a wallet, or the card
 * contingency's SSLCommerz store (from 2026-12-03); elsewhere e.g. `stripe` (shield lists every usable provider of the
 * workspace, with no country filter; BUG-1053). Open-ended so a new payments provider type-checks; label it from
 * `AdvanceView.provider_options`.
 */
export type AdvanceProvider = WalletProvider | 'sslcommerz' | 'stripe' | (string & {})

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
