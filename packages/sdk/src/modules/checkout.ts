/**
 * checkout — signed public order links and the public checkout API (owletly closer).
 * Server: services/core/internal/modules/checkout · docs: kb/architecture/modules/checkout.md.
 *
 * Two surfaces, one module:
 *
 *  1. PUBLIC (`/public/v1/checkout/…`, no credentials). The customer's mobile page (apps/checkout) calls
 *     these with the link token as the only credential. Every function takes `auth: false`, so a 401 never
 *     triggers the app's sign-out handler. Tokens are opaque (71 URL-safe characters); the tenant and the
 *     order are never readable from them. A dead link answers 404 with `code` `link_not_found`,
 *     `link_expired` or `link_revoked` (show "ask the seller for a new link", never a stack trace).
 *  2. TENANT (`/v1/checkout/…`, bearer token). The merchant console lists, creates and revokes links and
 *     reads the conversion funnel. Reads need `checkout.read` (every role); create/revoke need
 *     `checkout.link.manage` (sales, admin, owner). The shareable `url` of a link is a bearer secret and is
 *     only returned to callers who hold `checkout.link.manage`.
 *
 * Money is `<name>_minor` (integer paisa) + `currency` (BDT). Quantities are decimal strings ("2"); inputs
 * also accept numbers. Phones go in as typed (`01712345678`, `+880 1712-345678`) and are normalised to E.164
 * by the server; the public API never returns a full phone number or street address, only masked hints.
 *
 * The checkout app route is `/o/<token>`; `tokenFromUrl` extracts the token from a link URL.
 */
import type { RequestOptions, OwletlyClient } from '../client'
import type { ID, Page, Timestamp } from '../types'
import type { CheckoutConsent, CheckoutLink, CheckoutMeta, CheckoutSettings, CheckoutStats, CheckoutSubmission, CreateLinkInput, CreatedLink, CustomerStage, LinkPurpose, PolicyKind, PolicyTemplates, PolicyVersion, PublicLink, PublicPolicy, PublicQuote, PublicStatus, PublishPolicyInput, ShopDetails, ShopView, SubmitRequest, SubmitResult } from '../generated/checkout.generated'
export type * from '../generated/checkout.generated'

type Opts = Omit<RequestOptions, 'body' | 'query'>
type PublicOpts = Omit<Opts, 'auth'>

const enc = encodeURIComponent
const PUB = '/public/v1/checkout'
const API = '/v1/checkout'
/** Derived from the row and the clock: `submitted` = used (order placed / fee paid). */
export type LinkState = 'open' | 'submitted' | 'expired' | 'revoked'
export type LinkChannel = 'messenger' | 'instagram' | 'whatsapp' | 'live_stream' | 'web' | 'pos' | 'manual'
/**
 * The `payment_methods` setting (filtered by the workspace's country pack, ADR-0021): `cod` = cash on delivery;
 * `bkash` / `nagad` / `card` = pay online now through owletly payments once that provider is ready (the page offers them
 * as `online:<provider>`; Bangladesh: bKash and Nagad are both first-class, the shopper chooses — founders,
 * 2026-12-02); without a ready provider `bkash` / `nagad` = the legacy "pay in advance" collected by shield's
 * advance-fee flow, only with `legacy_wallet_methods`.
 */
export type PaymentMethod = 'cod' | 'bkash' | 'nagad' | 'card'
/** A payment choice on the page / in the submit body: a `PaymentMethod` or an online provider (`online:bkash`, `online:nagad`, `online:stripe`). */
export type PaymentChoice = PaymentMethod | `online:${string}`
/**
 * What the customer is waiting for: nothing, shield's confirmation call, or the advance-fee payment.
 * `advance_expired`: the advance-fee request lapsed unpaid; nothing can be paid now, the shop reviews the order
 * (asks again or cancels). `pay_advance` without `payment_url` means the request is still being issued: poll.
 */
export type NextActionType =
  | 'none'
  | 'await_call'
  | 'pay_advance'
  | 'advance_expired'
  /**
   * pay-first order: go to `payment_url` (the provider's hosted page; simulator: the TEST page), or, when
   * `cod_available`, `chooseCOD` (it cancels the open attempt)
   */
  | 'pay_online'
  /** pay-first order: the attempt failed / expired / was abandoned; retry (`payOnline`) or, when `cod_available`, `chooseCOD` */
  | 'payment_failed'
  /** pay-first order: the payment was received; the order is being confirmed (keep polling) */
  | 'paid'

/**
 * Problem `code`s a checkout page should handle (RFC 9457, `ProblemError.code`). 404: the link is dead.
 * 409 `link_used`: the link already produced an order for someone else. 422: the order system said no
 * (`price_changed` carries `unit_price_minor` and `product_id`; `insufficient_stock`, `product_unavailable`,
 * `variant_required`, `qty_edit_disabled`, `vouchers_disabled`, the voucher codes below, `order_phone_missing` …). 400 `validation_failed`
 * carries per-field `errors[]` (name, phone, address.line1, address.district, address.area, payment_method,
 * lines[i].qty …; outside Bangladesh also address.country `not_shipped`, address.city, address.region `unknown_region`,
 * address.post_code `invalid_postcode`, delivery_method `not_available`). 429 `rate_limited`: too many attempts on this link.
 */
export type CheckoutProblemCode =
  | 'link_not_found'
  | 'link_expired'
  | 'link_revoked'
  | 'link_used'
  | 'link_purpose_mismatch'
  | 'validation_failed'
  | 'price_changed'
  | 'qty_edit_disabled'
  | 'vouchers_disabled'
  | 'voucher_not_applicable'
  // voucher rejections, exactly as sales emits them (contracts.ErrVoucher*; 503 for vouchers_unavailable)
  | 'voucher_not_found'
  | 'voucher_expired'
  | 'voucher_already_redeemed'
  | 'voucher_min_order_not_met'
  | 'voucher_not_for_this_customer'
  | 'vouchers_unavailable'
  | 'order_not_draft'
  | 'order_phone_missing'
  | 'rate_limited'
  // the shop's details and policies (BUG-0600): a policy not published, a template with blanks left, a text not reviewed,
  // and a consent to policy versions the shop no longer publishes (409; `policies` = the versions published now)
  | 'policy_not_found'
  | 'template_blanks_left'
  | 'review_required'
  | 'policies_changed'
  | (string & {})
export const POLICY_KINDS: readonly PolicyKind[] = ['terms', 'refund', 'privacy', 'delivery']

/** How the order reaches the customer: shipped, or collected (`pickup`, outside Bangladesh when the shop offers it). */
export type DeliveryMethod = 'ship' | 'pickup'

export interface SubmitAddress {
  /** House, road, village / locality (at least 5 characters); outside Bangladesh the street address (at least 3). */
  line1: string
  /** Area / thana: mandatory when `rules.require_address_area` (Bangladesh). */
  area?: string
  upazila?: string
  /** Bangladesh: a District `name` (English) or `id`; anything else is a field error. Not used elsewhere. */
  district: string
  post_code?: string
  /** International address (`address_form.model: 'international'`): apartment / unit, city, state / region, country. */
  line2?: string
  city?: string
  /** A region `code` (or name) when the country has a list (Australia: `NSW`); free text otherwise. */
  region?: string
  /** ISO 3166-1 alpha-2; default `address_form.country`. Must be one of `address_form.countries`. */
  country?: string
}

/**
 * POST …/quote takes the submit-shaped body; only lines, address.district (Bangladesh), delivery_method (elsewhere),
 * payment_method and voucher_code are read.
 */
export type QuoteRequest = SubmitRequest

export interface CheckoutLinkDetail extends CheckoutLink {
  submissions: CheckoutSubmission[]
  /** Newest first. Absent from servers before 2026-12-19. */
  consents?: CheckoutConsent[]
}

// A type literal (not an interface) so it is assignable to the client's Query index signature.
export type ListLinksParams = {
  limit?: number
  cursor?: string | null
  purpose?: LinkPurpose
  channel?: LinkChannel
  state?: LinkState
  order_id?: ID
  contact_id?: ID
  /** true: only sandbox (test) links; false: only real ones; omitted: both. */
  sandbox?: boolean
}

/**
 * The checkout settings a workspace changes itself (`PUT /v1/checkout/settings`, `checkout.settings.manage`). Every
 * other key is operator-only (403 `setting_operator_only`).
 */
export interface MerchantCheckoutSettings {
  /** The small "Powered by owletly" line on shopper pages (D-587: on by default, the merchant may turn it off). */
  show_powered_by?: boolean
}

export type ShopDetailsInput = Pick<ShopDetails, 'legal_name' | 'address' | 'phone' | 'email'>

export type ShopChecklistKey = 'legal_name' | 'address' | 'phone' | 'email' | 'identity_number' | `policy.${PolicyKind}`

// ── client ───────────────────────────────────────────────────────────────────────────────────

export const checkout = {
  // ── public (the customer's page; no credentials) ──

  /** The page payload for a link; records the first open. 404 `link_not_found | link_expired | link_revoked` when dead. */
  getLink: (c: OwletlyClient, token: string, opts?: PublicOpts) =>
    c.get<PublicLink>(`${PUB}/links/${enc(token)}`, { ...opts, auth: false }),

  /** Price what the customer is about to order (delivery for the chosen district, voucher, edited quantities). No side effects. */
  quote: (c: OwletlyClient, token: string, input: QuoteRequest, opts?: PublicOpts) =>
    c.post<PublicQuote>(`${PUB}/links/${enc(token)}/quote`, input, { ...opts, auth: false }),

  /**
   * Place the order. Safe to retry: a fresh Idempotency-Key is generated per call (the client then retries
   * 502/504 with the same key), and the server answers a repeat from the same customer with the original order
   * (`replayed: true`). Field problems come back as 400 `validation_failed` with `errors[]`.
   */
  submit: (c: OwletlyClient, token: string, input: SubmitRequest, opts?: PublicOpts) =>
    c.post<SubmitResult>(`${PUB}/links/${enc(token)}/submit`, input, { idempotencyKey: true, ...opts, auth: false }),

  /**
   * The order status for a `public_status_token` (or an advance-fee / used checkout token). Poll while
   * `poll_after_seconds > 0`; `next_action.type === 'pay_advance'` carries the payment URL and amount.
   */
  orderStatus: (c: OwletlyClient, token: string, opts?: PublicOpts) =>
    c.get<PublicStatus>(`${PUB}/orders/${enc(token)}/status`, { ...opts, auth: false }),

  /**
   * Pay-first order whose payment failed: open a new attempt (the open one is handed back). The status carries
   * `next_action: pay_online`. 422 `not_an_online_payment` | `insufficient_stock`, 409 `cod_chosen`.
   */
  payOnline: (c: OwletlyClient, token: string, opts?: PublicOpts) =>
    c.post<PublicStatus>(`${PUB}/orders/${enc(token)}/pay`, undefined, { ...opts, auth: false }),

  /**
   * Pay-first order not paid: switch to cash on delivery (when `cod_available`). 422 `cod_not_available`,
   * 409 `already_paid` (a capture won the race).
   */
  chooseCOD: (c: OwletlyClient, token: string, opts?: PublicOpts) =>
    c.post<PublicStatus>(`${PUB}/orders/${enc(token)}/cod`, undefined, { ...opts, auth: false }),

  /** One of the shop's published policies (`site.policies`) for whoever holds the link. 404 `policy_not_found`. */
  policy: (c: OwletlyClient, token: string, kind: PolicyKind, opts?: PublicOpts) =>
    c.get<PublicPolicy>(`${PUB}/links/${enc(token)}/policies/${enc(kind)}`, { ...opts, auth: false }),

  /**
   * The advance-fee page: record the shopper's consent to `site.consent_policies` (the versions the page shows,
   * `accepted`) before calling shield's pay, which refuses without it (422 `consent_required`). A checkout records it
   * with the order instead (`accept_terms` on submit). 409 `policies_changed` when the shop published other versions
   * since; 422 `link_purpose_mismatch` on another link.
   */
  consent: (c: OwletlyClient, token: string, accepted: PolicyVersion[], opts?: PublicOpts & { networkNoticeVersion?: string }) => {
    const { networkNoticeVersion, ...rest } = opts ?? {}
    return c.post<{ recorded: boolean; policies: PolicyVersion[]; consented_at?: Timestamp }>(
      `${PUB}/links/${enc(token)}/consent`,
      { accept_terms: true, accepted_policies: accepted, ...(networkNoticeVersion ? { network_notice_version: networkNoticeVersion } : {}) },
      { ...rest, auth: false },
    )
  },

  // ── tenant (the merchant console) ──

  /** Newest first. Needs `checkout.read`. */
  listLinks: (c: OwletlyClient, params?: ListLinksParams, opts?: Opts) => c.page<CheckoutLink>(`${API}/links`, params, opts),
  /** One link with its submissions. Needs `checkout.read`. */
  getLinkDetail: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<CheckoutLinkDetail>(`${API}/links/${enc(id)}`, opts),
  /** Create a link to share in a chat (needs `checkout.link.manage`). */
  createLink: (c: OwletlyClient, input: CreateLinkInput, opts?: Opts) =>
    c.post<CreatedLink>(`${API}/links`, input, { idempotencyKey: true, ...opts }),
  /** Invalidate a link immediately. A link that already produced an order cannot be revoked (409 `link_used`). */
  revokeLink: (c: OwletlyClient, id: ID, reason?: string, opts?: Opts) =>
    c.post<CheckoutLink>(`${API}/links/${enc(id)}/revoke`, reason ? { reason } : undefined, opts),
  /**
   * The conversion funnel over the last `days` days of the workspace's zone (`timezone`) (default 30, max 366). Sandbox (test) links from
   * closer's "Try the agent" are excluded unless `includeSandbox`.
   */
  stats: (c: OwletlyClient, days?: number, opts?: Opts & { includeSandbox?: boolean }) => {
    const { includeSandbox, ...rest } = opts ?? {}
    const query: Record<string, number | boolean> = {}
    if (days !== undefined) query.days = days
    if (includeSandbox) query.include_sandbox = true
    return c.get<CheckoutStats>(`${API}/stats`, { ...rest, query })
  },
  /** Effective settings, payment methods, districts: everything the "new link" form needs. */
  meta: (c: OwletlyClient, opts?: Opts) => c.get<CheckoutMeta>(`${API}/meta`, opts),
  /**
   * Change the settings the workspace owns (needs `checkout.settings.manage`): today `show_powered_by`. Answers with
   * the effective settings. 403 `setting_operator_only` for any other key, 400 for a non-boolean value.
   */
  updateSettings: (c: OwletlyClient, input: MerchantCheckoutSettings, opts?: Opts) =>
    c.put<{ settings: CheckoutSettings }>(`${API}/settings`, input, opts),

  /** The shop's details, published policies and setup checklist (`checkout.read`). */
  shop: (c: OwletlyClient, opts?: Opts) => c.get<ShopView>(`${API}/shop`, opts),
  /** Plain policy templates filled with the shop's details (`checkout.read`). */
  shopTemplates: (c: OwletlyClient, lang: 'en' | 'bn', opts?: Opts) => c.get<PolicyTemplates>(`${API}/shop/templates`, { ...opts, query: { lang } }),
  /** Replace the shop's legal name, address, phone and e-mail (`checkout.settings.manage`; '' clears a field). */
  updateShopDetails: (c: OwletlyClient, input: ShopDetailsInput, opts?: Opts) => c.put<ShopView>(`${API}/shop/details`, input, opts),
  /** Publish a new version of a policy (`checkout.settings.manage`). The same text again publishes nothing new. */
  publishPolicy: (c: OwletlyClient, kind: PolicyKind, input: PublishPolicyInput, opts?: Opts) =>
    c.put<ShopView>(`${API}/shop/policies/${enc(kind)}`, input, opts),
  /** Take a policy off the shop's pages (earlier versions stay as the record of what shoppers agreed to). */
  withdrawPolicy: (c: OwletlyClient, kind: PolicyKind, opts?: Opts) => c.delete<ShopView>(`${API}/shop/policies/${enc(kind)}`, opts),
}

export type CheckoutApi = typeof checkout

/** Extract the token from a link URL (`https://pay.example.com/o/<token>`), or return the input if it already is one. */
export function tokenFromUrl(urlOrToken: string): string {
  const s = urlOrToken.trim().split(/[?#]/)[0] ?? ''
  const last = s.replace(/\/+$/, '').split('/').pop() ?? ''
  return last
}

/** True once a status will not change any more: stop polling. */
export function isFinalStage(stage: CustomerStage): boolean {
  return stage === 'delivered' || stage === 'returned' || stage === 'cancelled'
}

/** Page type for list responses, re-exported for convenience. */
export type CheckoutLinkPage = Page<CheckoutLink>

/** Query keys, so invalidation stays consistent across apps. */
export const checkoutKeys = {
  all: ['checkout'] as const,
  links: (params?: ListLinksParams) => ['checkout', 'links', params ?? {}] as const,
  link: (id: ID) => ['checkout', 'link', id] as const,
  stats: (days?: number) => ['checkout', 'stats', days ?? 30] as const,
  meta: () => ['checkout', 'meta'] as const,
  shop: () => ['checkout', 'shop'] as const,
  shopTemplates: (lang: 'en' | 'bn') => ['checkout', 'shop', 'templates', lang] as const,
  /** A published policy's text on a shopper page. */
  policy: (token: string, kind: PolicyKind) => ['checkout', 'public', 'policy', token, kind] as const,
  /** Public page state is per token and never shared across customers. */
  page: (token: string) => ['checkout', 'public', 'link', token] as const,
  status: (token: string) => ['checkout', 'public', 'status', token] as const,
}
