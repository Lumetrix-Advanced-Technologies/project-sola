/**
 * play — in-chat games and vouchers (owletly play): spin-the-wheel and scratch-card campaigns, signed public game
 * links, and the vouchers customers redeem at checkout.
 * Server: services/core/internal/modules/play · docs: kb/architecture/modules/play.md.
 *
 * Two surfaces, one module:
 *
 *  1. PUBLIC (`/public/v1/play/…`, no credentials). The game page opens `<origin>/play/<token>` and calls
 *     these with the link token as the only credential (every function here passes `auth: false`, so a 401 never
 *     signs the merchant out). The tenant is carried inside the token; nothing private is ever returned: no
 *     weights, stock, budgets or other customers. **The client only animates to the server's result**: call
 *     `playGame`, then spin the wheel / scratch the card to `segment_index` (see `segmentAngle`).
 *     A dead link answers 404 `link_not_found`, `link_expired` or `link_revoked` ("ask the shop for a new link").
 *  2. TENANT (`/v1/play/…`, bearer token). The merchant console manages campaigns and prizes, issues links to
 *     customers, reads plays, vouchers and stats. Reads need `play.read` (every role); everything that
 *     changes data, and seeing full voucher codes, needs `play.campaign.manage` (marketer, admin, owner).
 *     Voucher codes are bearer secrets: callers without `play.campaign.manage` get them masked (`K7••••••`).
 *
 * Money is `<name>_minor` (integer paisa) + `currency` (BDT). Percentages are basis points (1000 = 10%): a
 * `percent_off` prize `value` is basis points, an `amount_off` prize `value` is minor units. Times are RFC 3339.
 * Lists are cursor-paginated (`?limit=` 50 default, 200 max).
 *
 * Fairness: the outcome is drawn on the server with crypto/rand over the prizes that still have stock and fit the
 * campaign and daily budgets, inside one transaction that holds the campaign lock. Every play stores the
 * candidates, their weights and the roll (`Play.audit`); `audit_replay_ok` says the stored roll re-derives the prize.
 */
import type { RequestOptions, OwletlyClient } from '../client'
import type { ID, Page, Timestamp } from '../types'
import type { PublicMerchant } from './checkout'

type Opts = Omit<RequestOptions, 'body' | 'query'>
type PublicOpts = Omit<Opts, 'auth'>

const enc = encodeURIComponent
const PUB = '/public/v1/play'
const API = '/v1/play'

// ── enums ────────────────────────────────────────────────────────────────────────────────────

export type CampaignKind = 'spin_wheel' | 'scratch_card'
/** Stored lifecycle: draft → active ⇄ paused → ended (terminal). */
export type CampaignStatus = 'draft' | 'active' | 'paused' | 'ended'
/**
 * Time-aware view of the status: an `active` campaign is `scheduled` before `starts_at` and `ended` after
 * `ends_at` (the hourly sweep records the end a little later).
 */
export type CampaignPhase = 'draft' | 'scheduled' | 'live' | 'paused' | 'ended'
/**
 * `percent_off` value = basis points; `amount_off` value = minor units; `gift_product` adds `gift_product_id`
 * at zero price (value = the gift's cost, for budgeting); `free_delivery` waives the delivery charge;
 * `nothing` is the "try again" segment (no voucher).
 */
export type PrizeType = 'percent_off' | 'amount_off' | 'free_delivery' | 'gift_product' | 'nothing'
export type VoucherStatus = 'active' | 'redeemed' | 'expired' | 'voided'
export type PlayOutcome = 'win' | 'nothing'

/** What the game page should render for a link. */
export type GameState =
  | 'ready' // can play now
  | 'already_played' // used all plays: show `result` (the prize and voucher code)
  | 'not_started' // scheduled campaign
  | 'ended' // window closed
  | 'inactive' // draft or paused
  | 'exhausted' // every prize is claimed or over budget for now: come back later
  | 'game_disabled' // the merchant switched this game type off

/** Why a draw excluded a prize (stored in `Play.audit.excluded`). */
export type ExclusionReason = 'zero_weight' | 'stock' | 'budget' | 'daily_budget'

/**
 * Problem `code`s worth handling (RFC 9457, `ProblemError.code`).
 * Public: 404 `link_not_found|link_expired|link_revoked`; 409 `already_played`, `campaign_not_active`,
 * `campaign_not_started`, `campaign_ended`, `campaign_exhausted`; 422 `not_eligible`, `game_disabled`,
 * `contact_required`; 429 `rate_limited` (too many attempts on this link / plays from this device).
 * Tenant: 400 `validation_failed` (per-field `errors[]`, e.g. `prizes[0].value`); 409 `version_conflict`,
 * `invalid_transition`, `campaign_ended`, `campaign_not_deletable`, `prize_has_history`, `voucher_redeemed`;
 * 422 `no_prizes`, `no_winning_prize`, `prize_locked`, `kind_locked`, `too_many_prizes`, `game_disabled`,
 * `contact_required`, `not_eligible`; 403 `code_search_forbidden`; 503 `crm_unavailable`.
 */
export type PlayProblemCode =
  | 'link_not_found'
  | 'link_expired'
  | 'link_revoked'
  | 'already_played'
  | 'campaign_not_active'
  | 'campaign_not_started'
  | 'campaign_ended'
  | 'campaign_exhausted'
  | 'not_eligible'
  | 'game_disabled'
  | 'contact_required'
  | 'rate_limited'
  | 'validation_failed'
  | 'version_conflict'
  | 'invalid_transition'
  | 'campaign_not_deletable'
  | 'prize_has_history'
  | 'prize_locked'
  | 'kind_locked'
  | 'no_prizes'
  | 'no_winning_prize'
  | 'too_many_prizes'
  | 'voucher_redeemed'
  | 'code_search_forbidden'
  | 'crm_unavailable'
  | (string & {})

// ── shared bits ──────────────────────────────────────────────────────────────────────────────

/** Public look and feel of the game page. Colours are `#RRGGBB` (or `#RRGGBBAA`); `logo_url` must be https. */
export interface Theme {
  brand_name?: string
  logo_url?: string
  primary?: string
  secondary?: string
  background?: string
  text?: string
  title?: string
  title_bn?: string
  subtitle?: string
  subtitle_bn?: string
  cta_label?: string
  cta_label_bn?: string
  /** Default true. */
  sound?: boolean
  /** Default true. */
  confetti?: boolean
}

/** Who may play. Checked when a link is issued and again on every play. */
export interface Eligibility {
  /** Enforced when the crm provider exposes segment membership; recorded either way. */
  segment_id?: ID
  /** Excludes customers who have bought before (crm lifecycle `customer`). */
  new_customers_only: boolean
  /** The contact must carry at least one of these tags (normalised: lower-case, spaces → "-"). */
  tags_any?: string[]
}

// ── tenant: campaigns and prizes ─────────────────────────────────────────────────────────────

export interface Prize {
  id: ID
  campaign_id: ID
  label: string
  label_bn: string
  type: PrizeType
  /** percent_off: basis points; amount_off: minor units; gift_product: the gift's cost (minor); else 0. */
  value: number
  /** Relative weight (0 = never drawn). The chance is weight / Σ weights of the prizes that can be drawn. */
  weight: number
  /** Stock; null = unlimited. */
  max_awards: number | null
  /** Times it has come up (also counts "nothing"). */
  awarded_count: number
  min_order_minor: number
  /** null = the setting `default_voucher_validity_days`. */
  validity_days: number | null
  gift_product_id?: ID
  /** Cap on a percent_off discount, minor units. */
  max_discount_minor: number | null
  /** Expected-cost override for budgeting (null = computed from the type). */
  cost_minor: number | null
  color: string
  sort_order: number
  active: boolean
  created_at: Timestamp
  updated_at: Timestamp
  /** What one award is expected to cost; this is what is charged against the campaign budget. */
  expected_cost_minor: number
  /** Can be drawn right now ignoring budgets (active, weight > 0, stock left). */
  available: boolean
}

export interface Campaign {
  id: ID
  kind: CampaignKind
  name: string
  name_bn: string
  status: CampaignStatus
  phase: CampaignPhase
  starts_at: Timestamp | null
  ends_at: Timestamp | null
  /** Expected-cost budget; null = unlimited, 0 = free prizes only. */
  budget_minor: number | null
  /** Expected cost of every prize awarded so far. */
  spent_minor: number
  currency: string
  max_plays_per_contact: number
  eligibility: Eligibility
  theme: Theme
  plays_count: number
  awards_count: number
  /** When the window actually opened / the campaign ended (drive `play.campaign.started|ended`). */
  started_at: Timestamp | null
  ended_at: Timestamp | null
  /** Optimistic-lock counter: send it back in `updateCampaign` to detect concurrent edits. */
  version: number
  created_by?: ID
  created_at: Timestamp
  updated_at: Timestamp
}

/** A single-campaign response: always carries its prizes. List rows are plain `Campaign`s. */
export interface CampaignDetail extends Campaign {
  prizes: Prize[]
}

export interface PrizeInput {
  label: string
  label_bn?: string
  type: PrizeType
  value?: number
  weight: number
  max_awards?: number | null
  min_order_minor?: number
  validity_days?: number | null
  gift_product_id?: ID
  max_discount_minor?: number | null
  cost_minor?: number | null
  color?: string
  sort_order?: number
  active?: boolean
}

/** Absent fields stay; nullable fields accept `null` to clear. Type and terms freeze after the first award. */
export type PrizePatch = Partial<Omit<PrizeInput, 'max_awards' | 'validity_days' | 'max_discount_minor' | 'cost_minor' | 'gift_product_id'>> & {
  max_awards?: number | null
  validity_days?: number | null
  max_discount_minor?: number | null
  cost_minor?: number | null
  gift_product_id?: ID | null
}

export interface CampaignInput {
  kind: CampaignKind
  name: string
  name_bn?: string
  starts_at?: Timestamp | null
  ends_at?: Timestamp | null
  budget_minor?: number | null
  currency?: string
  /** Default 1. */
  max_plays_per_contact?: number
  /** The whole rule set (omitted rules are off). */
  eligibility?: Partial<Eligibility>
  /** The whole theme. */
  theme?: Theme
  /** Create the prizes with the campaign. */
  prizes?: PrizeInput[]
}

/** Absent fields stay; `starts_at`, `ends_at` and `budget_minor` accept `null`. The kind only changes in draft. */
export interface CampaignPatch {
  kind?: CampaignKind
  name?: string
  name_bn?: string
  starts_at?: Timestamp | null
  ends_at?: Timestamp | null
  budget_minor?: number | null
  max_plays_per_contact?: number
  /** Replaces the whole rule set (omitted rules are off), like `theme`. */
  eligibility?: Partial<Eligibility>
  theme?: Theme
  /** Send the `version` you loaded to fail with 409 `version_conflict` if someone else edited meanwhile. */
  version?: number
}

// A type literal (not an interface) so it is assignable to the client's Query index signature.
export type ListCampaignsParams = {
  limit?: number
  cursor?: string | null
  status?: CampaignStatus
  kind?: CampaignKind
}

// ── tenant: links ────────────────────────────────────────────────────────────────────────────

export interface IssueLinkInput {
  /** The customer the link is for. Omit for a shareable link (needs the setting `allow_anonymous_play`). */
  contact_id?: ID
  /** Default: the setting `link_ttl_hours` (72). Max 720. Not capped by the campaign window. */
  ttl_hours?: number
}

/** `reused: true` (HTTP 200): the contact already had a live link for this campaign, here it is again. */
export interface IssuedLink {
  id: ID
  campaign_id: ID
  contact_id?: ID
  /** The page to send the customer: `<public origin>/play/<token>`. A bearer secret: it is the credential. */
  url: string
  token: string
  expires_at: Timestamp
  reused: boolean
}

export interface Link {
  id: ID
  campaign_id: ID
  contact_id?: ID
  expires_at: Timestamp
  opened_at: Timestamp | null
  last_played_at: Timestamp | null
  plays_count: number
  revoked_at: Timestamp | null
  issued_via: 'api' | 'port' | 'seed'
  created_at: Timestamp
}

// ── tenant: plays, vouchers, stats ───────────────────────────────────────────────────────────

export interface AuditCandidate {
  prize_id: ID
  weight: number
  cost_minor: number
}

/**
 * The deterministic record of one draw. The candidates in order and the `roll` (0 ≤ roll < total_weight)
 * re-derive the winner: the first candidate whose running weight total exceeds the roll.
 */
export interface PlayAudit {
  algo: string
  roll: number
  total_weight: number
  candidates: AuditCandidate[]
  excluded?: { prize_id: ID; reason: ExclusionReason }[]
  budget_remaining_minor?: number
  daily_remaining_minor?: number
}

export interface Play {
  id: ID
  campaign_id: ID
  link_id?: ID
  contact_id?: ID
  prize_id?: ID
  voucher_id?: ID
  outcome: PlayOutcome
  expected_cost_minor: number
  currency: string
  audit: PlayAudit
  played_at: Timestamp
  prize_label?: string
  prize_type?: PrizeType
  /** True when replaying `audit` yields `prize_id`. */
  audit_replay_ok: boolean
}

// A type literal (not an interface) so it is assignable to the client's Query index signature.
export type ListPlaysParams = {
  limit?: number
  cursor?: string | null
  campaign_id?: ID
  contact_id?: ID
  outcome?: PlayOutcome
}

export interface Voucher {
  id: ID
  /** Masked (`K7••••••`) unless the caller holds `play.campaign.manage`. */
  code: string
  display_code: string
  contact_id?: ID
  campaign_id: ID
  prize_id?: ID
  play_id?: ID
  type: Exclude<PrizeType, 'nothing'>
  value: number
  min_order_minor: number
  max_discount_minor: number | null
  gift_product_id?: ID
  currency: string
  issued_at: Timestamp
  expires_at: Timestamp
  redeemed_at: Timestamp | null
  /** The sales order that redeemed it. */
  order_id?: ID
  /** The discount the order applied (from the sales order events). */
  discount_minor: number | null
  /** Times it was freed again after an order cancel. */
  released_count: number
  voided_at: Timestamp | null
  void_reason?: string
  status: VoucherStatus
  created_at: Timestamp
  prize_label?: string
}

// A type literal (not an interface) so it is assignable to the client's Query index signature.
export type ListVouchersParams = {
  limit?: number
  cursor?: string | null
  campaign_id?: ID
  contact_id?: ID
  status?: VoucherStatus
  /** Exact code (any case, separators ignored). Needs `play.campaign.manage` (403 `code_search_forbidden` otherwise). */
  code?: string
}

export interface DistributionRow {
  prize_id: ID
  label: string
  label_bn: string
  type: PrizeType
  active: boolean
  weight: number
  /** weight / Σ active weights, basis points. */
  configured_bp: number
  draws: number
  /** draws / all plays, basis points. */
  actual_bp: number
  max_awards: number | null
  /** Stock left; null = unlimited. */
  remaining: number | null
  expected_cost_minor: number
}

export interface VoucherStats {
  issued: number
  active: number
  redeemed: number
  expired: number
  voided: number
  /** redeemed / issued, basis points. */
  redemption_rate_bp: number
  /** Applied discount of redeemed vouchers, minor units. */
  discount_minor: number
}

export interface CampaignStats {
  campaign_id: ID
  status: CampaignStatus
  phase: CampaignPhase
  plays: number
  unique_contacts: number
  wins: number
  win_rate_bp: number
  /** Configured odds vs what happened, per prize. */
  distribution: DistributionRow[]
  vouchers: VoucherStats
  cost: {
    currency: string
    budget_minor: number | null
    /** Expected cost accounted at award time. */
    expected_spent_minor: number
    /** expected_spent / budget, basis points (null without a budget). */
    budget_used_bp: number | null
    /** What redemptions really cost. */
    realized_discount_minor: number
  }
  /** The funnel of links issued for the campaign. */
  links: { issued: number; opened: number; played: number }
}

export interface OverviewStats {
  campaigns: Record<CampaignStatus, number>
  plays_today: number
  wins_today: number
  spent_today_minor: number
  /** The setting `max_daily_budget_minor`; 0 = no cap. */
  daily_budget_minor: number
  vouchers: VoucherStats
  active_vouchers: number
  currency: string
  day_started_at: Timestamp
}

/** Everything the console's "new campaign" form needs. */
export interface PlayMeta {
  kinds: CampaignKind[]
  statuses: CampaignStatus[]
  prize_types: PrizeType[]
  /** Effective settings (defaults ⊕ global ⊕ tenant). */
  settings: PlaySettings
  /** The symbols voucher codes are made of (no 0, 1, I, L, O, U). */
  code_alphabet: string
  /** Whether each game type is switched on for the workspace. */
  flags: { 'play.spin_wheel': boolean; 'play.scratch_card': boolean }
  can_see_codes: boolean
}

export interface PlaySettings {
  default_voucher_validity_days: number
  voucher_code_length: number
  max_daily_budget_minor: number
  allow_anonymous_play: boolean
  link_ttl_hours: number
  max_plays_per_device_per_day: number
  max_play_attempts_per_link_per_hour: number
  assumed_order_value_minor: number
  assumed_delivery_cost_minor: number
  public_base_url: string
  /** Route of the game page under the public origin: `<origin><prefix>/<token>`. Default `/play`. */
  link_path_prefix: string
}

// ── public: the game page ────────────────────────────────────────────────────────────────────

/** One wheel segment / scratch outcome as the customer's page sees it (no weights, stock or costs). */
export interface PublicPrize {
  id: ID
  /** Position on the wheel; `PublicResult.segment_index` refers to it. */
  index: number
  label: string
  label_bn: string
  type: PrizeType
  /** percent_off: basis points; amount_off: minor units; else 0. */
  value: number
  min_order_minor: number
  max_discount_minor?: number
  validity_days: number
  color: string
}

export interface PublicCampaign {
  id: ID
  kind: CampaignKind
  name: string
  name_bn: string
  starts_at: Timestamp | null
  ends_at: Timestamp | null
  theme: Theme
}

/** The customer's voucher. The code is a bearer secret shown to the link holder only. */
export interface PublicVoucher {
  code: string
  /** Grouped for humans: "K7M2-9QXT". */
  display_code: string
  type: Exclude<PrizeType, 'nothing'>
  value: number
  min_order_minor: number
  currency: string
  expires_at: Timestamp
}

/** The outcome of a play, and what a returning visitor sees again. */
export interface PublicResult {
  play_id: ID
  outcome: PlayOutcome
  prize: PublicPrize | null
  /** Index of the prize in `segments` to animate to; -1 when it is not shown any more (use `prize`). */
  segment_index: number
  /** Present on a win. */
  voucher_code?: string
  expires_at?: Timestamp
  voucher?: PublicVoucher
  played_at: Timestamp
}

/** `GET /public/v1/play/games/{token}`. */
export interface PublicGame {
  /**
   * The seller, as the shop's checkout pages show it: name, initials, colour and whether "Powered by owletly" shows
   * (`show_powered_by`: on unless a paid plan turned it off). `campaign.theme`'s `brand_name`, `logo_url` and
   * `primary` override it on this page. Absent from servers before BUG-0625 (show the footer then).
   */
  merchant?: PublicMerchant
  campaign: PublicCampaign
  /** What the wheel / card can land on right now, in display order. Unavailable prizes are not shown. */
  segments: PublicPrize[]
  state: GameState
  can_play: boolean
  plays_remaining: number
  /** The customer's last play, when there is one. */
  result?: PublicResult
}

/** `POST /public/v1/play/games/{token}/play`. */
export interface PublicPlay extends PublicResult {
  plays_remaining: number
}

// ── client ───────────────────────────────────────────────────────────────────────────────────

export const play = {
  // ── public: the game page ──

  /**
   * The page config for a link: campaign, segments, theme and the customer's state. Safe to poll; it never
   * changes anything except marking the link "opened" the first time.
   */
  getGame: (c: OwletlyClient, token: string, opts?: PublicOpts) =>
    c.get<PublicGame>(`${PUB}/games/${enc(token)}`, { ...opts, auth: false }),
  /**
   * Play. The server draws the result; animate to `segment_index`, then show `voucher_code`. Sends an
   * Idempotency-Key, so a retried tap (flaky network, 502/504) replays the stored result instead of failing
   * with 409 `already_played`.
   */
  playGame: (c: OwletlyClient, token: string, opts?: PublicOpts) =>
    c.post<PublicPlay>(`${PUB}/games/${enc(token)}/play`, undefined, { idempotencyKey: true, ...opts, auth: false }),

  // ── tenant: campaigns ──

  listCampaigns: (c: OwletlyClient, params?: ListCampaignsParams, opts?: Opts) => c.page<Campaign>(`${API}/campaigns`, params, opts),
  getCampaign: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<CampaignDetail>(`${API}/campaigns/${enc(id)}`, opts),
  /** Creates a draft (optionally with its prizes). Needs `play.campaign.manage`. */
  createCampaign: (c: OwletlyClient, input: CampaignInput, opts?: Opts) =>
    c.post<CampaignDetail>(`${API}/campaigns`, input, { idempotencyKey: true, ...opts }),
  updateCampaign: (c: OwletlyClient, id: ID, patch: CampaignPatch, opts?: Opts) =>
    c.patch<CampaignDetail>(`${API}/campaigns/${enc(id)}`, patch, opts),
  /** Only a draft that never ran can be deleted (409 `campaign_not_deletable`): end it instead. */
  deleteCampaign: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<void>(`${API}/campaigns/${enc(id)}`, opts),
  /**
   * Draft or paused → active. Needs a prize that can be drawn and one that gives a voucher (422 `no_prizes`,
   * `no_winning_prize`), and the game type switched on (422 `game_disabled`).
   */
  activateCampaign: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<CampaignDetail>(`${API}/campaigns/${enc(id)}/activate`, undefined, opts),
  /** Active → paused. Vouchers already issued keep working. */
  pauseCampaign: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<CampaignDetail>(`${API}/campaigns/${enc(id)}/pause`, undefined, opts),
  /** Terminal. Vouchers already issued keep working until they expire. */
  endCampaign: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<CampaignDetail>(`${API}/campaigns/${enc(id)}/end`, undefined, opts),
  campaignStats: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<CampaignStats>(`${API}/campaigns/${enc(id)}/stats`, opts),

  // ── tenant: prizes ──

  listPrizes: (c: OwletlyClient, campaignId: ID, opts?: Opts) => c.get<{ data: Prize[] }>(`${API}/campaigns/${enc(campaignId)}/prizes`, opts),
  addPrize: (c: OwletlyClient, campaignId: ID, input: PrizeInput, opts?: Opts) =>
    c.post<Prize>(`${API}/campaigns/${enc(campaignId)}/prizes`, input, { idempotencyKey: true, ...opts }),
  /** Weights, stock, labels, colour and `active` stay editable; type and terms freeze after the first award (422 `prize_locked`). */
  updatePrize: (c: OwletlyClient, campaignId: ID, prizeId: ID, patch: PrizePatch, opts?: Opts) =>
    c.patch<Prize>(`${API}/campaigns/${enc(campaignId)}/prizes/${enc(prizeId)}`, patch, opts),
  /** Only an unawarded prize (409 `prize_has_history`): otherwise set `active: false`. */
  deletePrize: (c: OwletlyClient, campaignId: ID, prizeId: ID, opts?: Opts) =>
    c.delete<void>(`${API}/campaigns/${enc(campaignId)}/prizes/${enc(prizeId)}`, opts),

  // ── tenant: links ──

  /** Issue (or get back) the customer's play link. Needs `play.campaign.manage`. */
  issueLink: (c: OwletlyClient, campaignId: ID, input: IssueLinkInput = {}, opts?: Opts) =>
    c.post<IssuedLink>(`${API}/campaigns/${enc(campaignId)}/links`, input, opts),
  /** The page answers `link_revoked` from then on; plays and vouchers already made stay valid. */
  revokeLink: (c: OwletlyClient, linkId: ID, opts?: Opts) => c.post<Link>(`${API}/links/${enc(linkId)}/revoke`, undefined, opts),

  // ── tenant: plays, vouchers, stats ──

  listPlays: (c: OwletlyClient, params?: ListPlaysParams, opts?: Opts) => c.page<Play>(`${API}/plays`, params, opts),
  listVouchers: (c: OwletlyClient, params?: ListVouchersParams, opts?: Opts) => c.page<Voucher>(`${API}/vouchers`, params, opts),
  getVoucher: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Voucher>(`${API}/vouchers/${enc(id)}`, opts),
  /** Cancels an unredeemed voucher (idempotent). A redeemed one belongs to its order: 409 `voucher_redeemed`. */
  voidVoucher: (c: OwletlyClient, id: ID, reason?: string, opts?: Opts) =>
    c.post<Voucher>(`${API}/vouchers/${enc(id)}/void`, reason ? { reason } : undefined, opts),
  /** The workspace at a glance: campaigns by status, today's plays and spend, voucher funnel. */
  overview: (c: OwletlyClient, opts?: Opts) => c.get<OverviewStats>(`${API}/stats`, opts),
  /** Effective settings, flags and enums: everything the "new campaign" form needs. */
  meta: (c: OwletlyClient, opts?: Opts) => c.get<PlayMeta>(`${API}/meta`, opts),
}

export type PlayApi = typeof play

// ── helpers ──────────────────────────────────────────────────────────────────────────────────

/** Extract the token from a play link URL (`https://shop.example/play/<token>`), or return the input if it already is one. */
export function tokenFromUrl(urlOrToken: string): string {
  const s = urlOrToken.trim().split(/[?#]/)[0] ?? ''
  return s.replace(/\/+$/, '').split('/').pop() ?? ''
}

/** Basis points → percent (1000 → 10). */
export function bpToPercent(bp: number): number {
  return bp / 100
}

/**
 * Where a wheel with `count` equal segments must stop so segment `index` sits under a pointer at the top:
 * the rotation in degrees (clockwise) of the segment's centre. Add whole turns for the spin animation:
 * `rotation = turns * 360 + segmentAngle(i, n)`.
 */
export function segmentAngle(index: number, count: number): number {
  if (count <= 0 || index < 0) return 0
  return (360 - ((index + 0.5) * 360) / count) % 360
}

/** True when the page should offer the play button. */
export function canPlay(game: Pick<PublicGame, 'state' | 'can_play'>): boolean {
  return game.can_play && game.state === 'ready'
}

/** The voucher a returning visitor should still be shown after the campaign ended. */
export function wonVoucher(result: PublicResult | undefined): PublicVoucher | undefined {
  return result?.outcome === 'win' ? result.voucher : undefined
}

/** Groups a raw code for display (`K7M29QXT` → `K7M2-9QXT`). */
export function formatVoucherCode(code: string): string {
  return code.replace(/[^A-Za-z0-9]/g, '').toUpperCase().replace(/(.{4})(?=.)/g, '$1-')
}

/** Page type for list responses, re-exported for convenience. */
export type CampaignPage = Page<Campaign>

/** Query keys, so invalidation stays consistent across apps. */
export const playKeys = {
  all: ['play'] as const,
  campaigns: (params?: ListCampaignsParams) => ['play', 'campaigns', params ?? {}] as const,
  campaign: (id: ID) => ['play', 'campaign', id] as const,
  stats: (id: ID) => ['play', 'campaign', id, 'stats'] as const,
  plays: (params?: ListPlaysParams) => ['play', 'plays', params ?? {}] as const,
  vouchers: (params?: ListVouchersParams) => ['play', 'vouchers', params ?? {}] as const,
  voucher: (id: ID) => ['play', 'voucher', id] as const,
  overview: () => ['play', 'overview'] as const,
  meta: () => ['play', 'meta'] as const,
  /** Public page state is per token and never shared across customers. */
  game: (token: string) => ['play', 'public', 'game', token] as const,
}
