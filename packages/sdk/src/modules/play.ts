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
import type { ID, Page } from '../types'
import type { Campaign, CampaignInput, CampaignKind, CampaignPatch, CampaignStats, CampaignStatus, IssueLinkInput, IssuedLink, Link, OverviewStats, Play, PlayOutcome, PlaySettings, Prize, PrizeInput, PrizeType, PublicGame, PublicResult, PublicVoucher, Voucher, VoucherStatus } from '../generated/play.generated'
export type * from '../generated/play.generated'

type Opts = Omit<RequestOptions, 'body' | 'query'>
type PublicOpts = Omit<Opts, 'auth'>

const enc = encodeURIComponent
const PUB = '/public/v1/play'
const API = '/v1/play'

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

/** A single-campaign response: always carries its prizes. List rows are plain `Campaign`s. */
export interface CampaignDetail extends Campaign {
  prizes: Prize[]
}

/** Absent fields stay; nullable fields accept `null` to clear. Type and terms freeze after the first award. */
export type PrizePatch = Partial<Omit<PrizeInput, 'max_awards' | 'validity_days' | 'max_discount_minor' | 'cost_minor' | 'gift_product_id'>> & {
  max_awards?: number | null
  validity_days?: number | null
  max_discount_minor?: number | null
  cost_minor?: number | null
  gift_product_id?: ID | null
}

// A type literal (not an interface) so it is assignable to the client's Query index signature.
export type ListCampaignsParams = {
  limit?: number
  cursor?: string | null
  status?: CampaignStatus
  kind?: CampaignKind
}

// A type literal (not an interface) so it is assignable to the client's Query index signature.
export type ListPlaysParams = {
  limit?: number
  cursor?: string | null
  campaign_id?: ID
  contact_id?: ID
  outcome?: PlayOutcome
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
