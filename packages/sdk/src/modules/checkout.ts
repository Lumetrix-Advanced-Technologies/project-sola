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
import type { ID, OrderStatus, Page, Timestamp } from '../types'

type Opts = Omit<RequestOptions, 'body' | 'query'>
type PublicOpts = Omit<Opts, 'auth'>

const enc = encodeURIComponent
const PUB = '/public/v1/checkout'
const API = '/v1/checkout'

// ── enums ────────────────────────────────────────────────────────────────────────────────────

/** What a link is for. Staff can create `checkout` and `order_status`; the others are issued by other modules. */
export type LinkPurpose = 'checkout' | 'live_checkout' | 'advance_fee' | 'order_status'
/** `cart`: a prefilled cart, the order is created on submit. `order`: tied to an existing order. */
export type LinkKind = 'cart' | 'order'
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
export type SubmissionOutcome = 'order_created' | 'order_updated' | 'rejected'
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
/** The order lifecycle simplified for the customer-facing status page. */
export type CustomerStage =
  | 'received'
  | 'verifying'
  | 'awaiting_payment'
  | 'confirmed'
  | 'shipped'
  | 'delivered'
  | 'returned'
  | 'cancelled'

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

// ── shared bits ──────────────────────────────────────────────────────────────────────────────

/** One product on a link's cart. */
export interface CartLine {
  product_id: ID
  /** Decimal string on the wire ("2"); numbers are accepted on input. */
  qty: string | number
  /** Free-text label, e.g. "M / red". */
  variant?: string
}

export interface District {
  /** Stable URL-safe id ("cox-s-bazar"). */
  id: string
  /** Canonical English spelling: what orders store. */
  name: string
  name_bn: string
  /** A Division id. */
  division: string
}

export interface Division {
  id: string
  name: string
  name_bn: string
}

// ── public: the checkout page ────────────────────────────────────────────────────────────────

export interface PublicLinkMeta {
  purpose: LinkPurpose
  kind: LinkKind
  state: LinkState
  channel: LinkChannel
  expires_at: Timestamp
  expires_in_seconds: number
}

/**
 * The store header of the page: the business owner is the seller (D-587). `name` is the store's `merchant_name`,
 * else the workspace's name.
 */
export interface PublicMerchant {
  name: string
  /** Up to two letters for the avatar. */
  initials: string
  /** The shop's brand colour (hex): `logo_color` setting. Empty (default) = a neutral page, never owletly's colours (D-587). */
  logo_color: string
  /** Render the small "Powered by owletly" footer: merchant setting `show_powered_by` (default on; absent = show). */
  show_powered_by?: boolean
}

/** A policy a shop publishes on its pages (BUG-0600), in footer order. */
export type PolicyKind = 'terms' | 'refund' | 'privacy' | 'delivery'
export const POLICY_KINDS: readonly PolicyKind[] = ['terms', 'refund', 'privacy', 'delivery']

/** The business identity number the shop shows (shield's `merchant_identity_type` / `_number`, DCOG ৩.১.১২). */
export interface PublicIdentity {
  type: string
  label: string
  label_bn: string
  number: string
}

export interface PublicPolicyRef {
  kind: PolicyKind
  version: number
  published_at: Timestamp
}

/** A policy as the shopper agreed to it (a consent names the versions the page showed). */
export interface PolicyVersion {
  kind: PolicyKind
  version: number
}

/**
 * The shop's own content for a shopper page's footer (BUG-0600; SSLCommerz's website review): who the seller is and
 * the policies it published. `consent_policies` are the published policies the shopper agrees to before paying online
 * (the unchecked box; send `accept_terms: true`); empty = no box.
 */
export interface PublicSite {
  legal_name?: string
  address?: string
  phone?: string
  email?: string
  identity?: PublicIdentity
  policies: PublicPolicyRef[]
  consent_policies: PolicyKind[]
}

/** A policy's text as the shopper reads it (`GET …/links/{token}/policies/{kind}`). Plain text with blank-line paragraphs. */
export interface PublicPolicy {
  kind: PolicyKind
  version: number
  body: string
  published_at: Timestamp
}

export interface PublicVariant {
  product_id: ID
  sku: string
  name: string
  attributes?: Record<string, string>
  available: boolean
  /** Sold ahead of stock (see `PublicPayment.online_blocked_for_pre_order`). From 2026-12-18 (BUG-1012). */
  pre_order?: boolean
}

/** One cart line with its live quote (seasonal, event and off-season pricing already applied). */
export interface PublicLine {
  product_id: ID
  sku?: string
  name: string
  name_bn?: string
  image_url?: string
  unit?: string
  variant?: string
  attributes?: Record<string, string>
  qty: string
  /** Highest quantity the customer may enter for this line. */
  max_qty: string
  /**
   * false: the cart is fixed — the merchant disabled quantity edits, the link confirms an existing order, or it
   * sells a live-stream stock lock (exactly what the lock holds).
   */
  editable: boolean
  currency: string
  unit_price_minor: number
  /** The regular price, for "was ৳X" displays. */
  list_price_minor: number
  line_total_minor: number
  /** "base" | "season" | "off_season" | "pre_order" | "event:<code>". */
  price_rule?: string
  price_detail?: string
  event_name?: string
  /** When the quoted price stops being valid (send it back as `expected_unit_price_minor`). */
  valid_until?: Timestamp
  available: boolean
  pre_order: boolean
  /** Template product: the customer must pick one of `variants` (send that variant's `product_id`). */
  variant_required?: boolean
  /** "unavailable" | "product_removed" | "variant_required". */
  unavailable_reason?: string
  variants?: PublicVariant[]
}

/**
 * Items-only totals, shown before a district is chosen. For a draft-order link these are the draft's own prices
 * (the ones the customer confirms), and `discount_minor` is the order-level discount staff gave; a cart link has 0.
 */
export interface PublicTotals {
  currency: string
  item_count: number
  items_minor: number
  discount_minor: number
}

/** Delivery charge per zone for this cart (the page re-quotes with `quote` once a district is picked). Bangladesh only. */
export interface PublicDelivery {
  currency: string
  inside_dhaka_minor: number
  outside_dhaka_minor: number
}

/** A state / region of a country with a closed list (Australia: `NSW` "New South Wales"). */
export interface AddressRegion {
  code: string
  name: string
}

/** The address rules of one country the shop ships to (international address; BUG-0490). */
export interface CountryRules {
  /** ISO 3166-1 alpha-2. The page names it with `Intl.DisplayNames`. */
  country: string
  /** The platform knows this country's rules (Australia); otherwise free-text region and an optional postcode. */
  known: boolean
  city_label: string
  region_label: string
  /** A closed list: the region field is a picker sending the `code`. */
  regions?: AddressRegion[]
  region_required: boolean
  postcode_label: string
  /** An anchored regular expression the page may apply ("^[0-9]{4}$"); the server checks it again. */
  postcode_pattern?: string
  postcode_required: boolean
  postcode_example?: string
  calling_code?: string
  phone_example?: string
}

/**
 * How the page asks for the address (added 2026-12-18, BUG-0490). `bd_district`: Bangladesh — `districts` /
 * `divisions`, a Bangladeshi mobile required. `international` (every other country): country, line1, line2, city,
 * region, post_code, validated per `countries` (the workspace's country first); the phone is optional. Older servers
 * omit it (= `bd_district`).
 */
export interface PublicAddressForm {
  model: 'bd_district' | 'international'
  /** The default country of the address. */
  country: string
  phone_required: boolean
  countries?: CountryRules[]
}

/**
 * The merchant's own shipping on an international page (BUG-0490), instead of `delivery`'s Dhaka zones: what this cart
 * costs to ship (a flat rate per order, 0 once `free_over_minor` is reached), and pickup (free) when offered.
 */
export interface PublicShipping {
  currency: string
  ship_minor: number
  /** 0 = no free-shipping threshold. */
  free_over_minor: number
  pickup: boolean
  pickup_instructions?: string
  /** A draft-order link keeps the method staff chose; absent = the customer chooses. */
  method?: DeliveryMethod
}

/** How the order reaches the customer: shipped, or collected (`pickup`, outside Bangladesh when the shop offers it). */
export type DeliveryMethod = 'ship' | 'pickup'

/**
 * A non-fatal problem while pricing the page (`quote_error`): the page renders but cannot be submitted as is.
 * Codes: `order_not_draft`, `order_not_found`, `order_phone_missing` (draft-order link; the seller must add the
 * phone first), `currency_mismatch` (items priced in different currencies), `orders_unavailable`, or whatever
 * the order system answered (`insufficient_stock`, …).
 */
export interface PublicProblem {
  code: string
  message: string
}

export interface PaymentOption {
  /** What to send as `payment_method`. */
  method: PaymentChoice
  /** `online`: pay now on the provider's page (the order is confirmed once paid); `advance`: legacy shield advance flow. */
  kind: 'cod' | 'online' | 'advance'
  label: string
  label_bn: string
  /**
   * Online only: the payments provider (`bkash`, `nagad`, `stripe`; `sslcommerz` — channel `card` — while the operator's
   * Bangladesh card contingency is on and the shop has connected its own SSLCommerz store).
   */
  provider?: string
  /** Online only: the country-pack method it serves (`bkash`, `card`). */
  channel?: string
  /** Online only: `simulator` | `test` | `live` — show a TEST badge unless `live`. */
  mode?: string
  /** Who the shopper pays, when the provider's page carries a gateway's brand (SSLCommerz: the shop, directly). From 2026-12-03. */
  note?: string
  note_bn?: string
}

export interface PublicPayment {
  default: PaymentChoice
  options: PaymentOption[]
  /**
   * The `online` options are not for a cart with a pre-order line (a line's or the chosen variant's `pre_order`): the
   * country allows only a small advance for goods not ready to ship (Bangladesh, DCOG 2021 ৩.২.১০), so such a cart is
   * paid on delivery and a submit with an online choice answers 422 `prepayment_not_for_pre_order`. From 2026-12-18
   * (BUG-1012).
   */
  online_blocked_for_pre_order?: boolean
}

/** The online prepayment of a pay-first order (no card data, no PII). */
export interface PublicOnlinePayment {
  state: 'awaiting_payment' | 'paid' | 'failed' | 'cod_fallback' | 'needs_review' | 'cancelled'
  provider: string
  method: string
  mode?: string
  amount_minor: number
  currency: string
  /** Attempts opened so far. */
  attempts: number
  failure_code?: string
  can_retry: boolean
  cod_available: boolean
}

/** Masked, so a forwarded link does not reveal who the customer is. */
export interface PublicPrefill {
  name?: string
  /** "01•••••5678". */
  phone_masked?: string
  /** true: a phone is on file and the customer may leave the field blank to keep it. */
  has_phone: boolean
  /** Masked: never the street. An international address gives its city, region and country instead of a district. */
  address?: { line1_hint?: string; area?: string; district?: string; division?: string; city?: string; region?: string; country?: string }
  /** true: an address is on file and the customer may leave the address blank to keep it. */
  has_address: boolean
}

/** Constraints the page applies client-side; the server enforces them again. */
export interface PublicRules {
  /** For this link: false for draft-order and live (stock-lock) links whatever the store setting says. */
  allow_qty_edit: boolean
  max_qty_per_line: number
  require_address_area: boolean
  /** Show the voucher field (`checkout.vouchers` flag; never on a draft-order link). */
  vouchers_enabled: boolean
  min_address_length: number
  min_name_length: number
  /**
   * The page makes, keeps and sends its device code with the order (beta D6): only where shield scores it
   * (`shield.device_reuse` on for the workspace). Absent on older servers: no code.
   */
  device_check?: boolean
}

/** Present when the link already produced an order. */
export interface SubmittedInfo {
  order_number: string
  public_status_token?: string
  status_url?: string
  outcome: SubmissionOutcome
  submitted_at: Timestamp
}

export interface PublicAdvance {
  amount_minor: number
  currency: string
  /**
   * The providers an advance fee can be paid with. Since 2026-12-02 shield collects it through online payments
   * (ADR-0021 step 4): the workspace's usable payments providers, pack default first (Bangladesh: `bkash` and
   * `nagad`, both enabled by default since 2026-12-02, each once ready). Independent of the store's `payment_methods`, which is how the ORDER is
   * paid: a COD-only store still collects shield's advance fee. shield's payment page
   * (`/public/v1/shield/advance/{token}`) has the authoritative list for the store.
   */
  methods: PaymentMethod[]
  /** true once shield applied a payment to the order (an unallocated payment leaves the link payable). */
  paid: boolean
}

/** What the customer should do now. `payment_url` is set for `pay_advance` and `pay_online`. */
export interface NextAction {
  type: NextActionType
  payment_url?: string
  amount_minor?: number
  currency?: string
  expires_at?: Timestamp
  /** Online payments only. */
  provider?: string
  failure_code?: string
  can_retry?: boolean
  cod_available?: boolean
}

export interface PublicOrderLine {
  product_id: ID
  sku?: string
  name: string
  qty: string
  unit_price_minor: number
  line_total_minor: number
}

export interface PublicOrderTotals {
  currency: string
  item_count: number
  items_minor: number
  discount_minor: number
  tax_minor: number
  /** true: prices already include the tax (tax_minor is informational). */
  tax_included: boolean
  /** The workspace country's tax name: "VAT" (BD), "GST" (AU), "" where no regime is configured. */
  tax_label: string
  delivery_minor: number
  total_minor: number
  paid_minor: number
  /** Cash to hand over on delivery. */
  due_minor: number
}

export interface Tracking {
  courier: string
  tracking_id: string
}

/** The customer-facing order status. Shield decides asynchronously: poll after `poll_after_seconds` (0 = stop). */
export interface PublicStatus {
  order_number: string
  status: OrderStatus
  stage: CustomerStage
  next_action: NextAction
  poll_after_seconds: number
  payment_method: string
  totals: PublicOrderTotals
  lines: PublicOrderLine[]
  delivery_district?: string
  /** Outside Bangladesh (or a pickup order): how the order reaches the customer and where it ships (no street). */
  delivery_method?: DeliveryMethod
  delivery_city?: string
  delivery_region?: string
  delivery_country?: string
  tracking?: Tracking
  /** Pay-first orders: the online payment. */
  payment?: PublicOnlinePayment
  placed_at: Timestamp
  updated_at: Timestamp
}

/**
 * GET /public/v1/checkout/links/{token}. Which blocks are present depends on the link:
 *  - an orderable link (`checkout`, `live_checkout`): merchant, lines, totals, address_form, then delivery,
 *    districts and divisions (Bangladesh) or shipping (elsewhere), payment, prefill, rules (and `quote_error` when
 *    sales could not price it). A draft-order link (`kind:
 *    'order'`) has no `payment`: the order keeps the payment method staff agreed, and a `payment_method` sent
 *    on quote or submit is ignored;
 *  - a used link: `submitted` (+ `status`);
 *  - `order_status`: `status`; `advance_fee`: `advance` (+ `status`).
 * Opening the page records the first open (funnel), at most once per link.
 */
export interface PublicLink {
  link: PublicLinkMeta
  merchant: PublicMerchant
  /** The shop's details and published policies (every link purpose); absent when the shop gave none (BUG-0600). */
  site?: PublicSite
  lines?: PublicLine[]
  totals?: PublicTotals
  delivery?: PublicDelivery
  quote_error?: PublicProblem
  districts?: District[]
  divisions?: Division[]
  address_form?: PublicAddressForm
  shipping?: PublicShipping
  payment?: PublicPayment
  prefill?: PublicPrefill
  rules?: PublicRules
  submitted?: SubmittedInfo
  advance?: PublicAdvance
  status?: PublicStatus
}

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

export interface RequestLine {
  /** A line of the link, or (for a template line) one of its variants. */
  product_id: ID
  qty: string | number
  /** The price the customer was shown; a changed price answers 422 `price_changed` instead of surprising them. */
  expected_unit_price_minor?: number
}

/**
 * POST …/submit. Leave `name`, `phone` and `address` blank to keep what the link's contact already has on file
 * (see `prefill.has_phone` / `has_address`). Omit `lines` to order the cart exactly as the link offers it.
 * Removing a line = leaving it out (at least one must remain; needs `rules.allow_qty_edit`).
 */
export interface SubmitRequest {
  name?: string
  phone?: string
  address?: Partial<SubmitAddress>
  lines?: RequestLine[]
  /** Default: `payment.default`. `online:<provider>` creates the order unpaid (a draft holding its stock) and answers `next_action: pay_online`. */
  payment_method?: PaymentChoice
  /** Only when `rules.vouchers_enabled`. */
  voucher_code?: string
  note?: string
  /** Outside Bangladesh: `pickup` when `shipping.pickup` (no address needed); default `ship`. */
  delivery_method?: DeliveryMethod
  /**
   * The shopper ticked the (unchecked) box agreeing to `site.consent_policies`. Required to pay online while the shop
   * publishes any of them (400 `validation_failed`, field `accept_terms`); recorded with the order (BUG-0600).
   */
  accept_terms?: boolean
  /**
   * With `accept_terms`: the versions of those policies the page showed (`site.policies`). Paying online they must be
   * the ones published now, else 409 `policies_changed` (show the page's policies again and ask again).
   */
  accepted_policies?: PolicyVersion[]
  /**
   * The shopper fraud-check notice the page shows (D-1686; the checkout app's `NETWORK_NOTICE_VERSION`), kept on the
   * order's consent record: shield shares the order with the Owletly network only when it is the version recorded as
   * current. A version the pages never showed is not recorded.
   */
  network_notice_version?: string
  /**
   * The browser's random device code (beta D6; the checkout app's `deviceKey()`, 32 lowercase hex characters). Never
   * stored: checkout keeps a keyed pseudonym of it on the order's consent for 30 days, and only when
   * `network_notice_version` names a notice that mentions it; shield's DEVICE_REUSE reads it. Any other value is ignored.
   */
  device_key?: string
}

export interface SubmitResult {
  order_number: string
  /** A different link token (purpose `order_status`): poll `status` with it; it outlives the checkout link. */
  public_status_token: string
  status_url: string
  status: OrderStatus
  stage: CustomerStage
  next_action: NextAction
  totals: PublicOrderTotals
  outcome: Exclude<SubmissionOutcome, 'rejected'>
  /** true: this link had already produced this customer's order (double tap, retry); nothing was created. */
  replayed: boolean
  /** Pay-first orders (`payment_method: 'online:<provider>'`): the online payment; `next_action` is `pay_online`. */
  payment?: PublicOnlinePayment
}

/**
 * POST …/quote takes the submit-shaped body; only lines, address.district (Bangladesh), delivery_method (elsewhere),
 * payment_method and voucher_code are read.
 */
export type QuoteRequest = SubmitRequest

export interface PublicQuote {
  lines: PublicOrderLine[]
  totals: PublicOrderTotals
  /**
   * false until a district is chosen: `totals.delivery_minor` is then 0 and `total_minor` / `due_minor` exclude
   * delivery (the charge depends on the district; ask for it before showing a payable total).
   */
  delivery_known: boolean
  district?: string
  voucher_applied: boolean
  payment_method: PaymentChoice
  /** Outside Bangladesh: what the quote priced (delivery is then known without an address). */
  delivery_method?: DeliveryMethod
}

// ── tenant: the merchant console ─────────────────────────────────────────────────────────────

export interface LinkSource {
  conversation_id?: string
  live_session_id?: ID
  ad_id?: string
  post_id?: string
  campaign_id?: string
  note?: string
  /** A test link from closer's "Try the agent" sandbox. */
  sandbox?: boolean
}

/** A link as the console sees it. `url` is only present for callers with `checkout.link.manage`. */
export interface CheckoutLink {
  id: ID
  kind: LinkKind
  purpose: LinkPurpose
  state: LinkState
  channel: LinkChannel
  order_id?: ID
  /** The cart link an `order_status` link was issued from. */
  parent_link_id?: ID
  contact_id?: ID
  cart: CartLine[]
  source: LinkSource
  /** The live stock lock a live link sells. */
  reservation_ref?: string
  /** Advance fee to collect (`advance_fee` links). */
  amount_minor?: number
  currency?: string
  expires_at: Timestamp
  opened_at?: Timestamp
  last_opened_at?: Timestamp
  open_count: number
  submitted_at?: Timestamp
  revoked_at?: Timestamp
  revoke_reason?: string
  uses: number
  max_uses: number
  /** "user:<id> (<name>)" · "system:closer" · "system:seed" · "system:checkout". */
  created_by: string
  seeded?: boolean
  /** A test link from closer's "Try the agent" sandbox: left out of `stats` unless `include_sandbox`. */
  sandbox?: boolean
  created_at: Timestamp
  /** Shareable link (bearer secret). Present for open and submitted links when the caller may manage links. */
  url?: string
}

/** Every attempt to submit a link: the dispute record (no phone number, no street address, no name). */
export interface CheckoutSubmission {
  id: ID
  link_id: ID
  outcome: SubmissionOutcome
  /** The problem code of a rejection ("insufficient_stock", "price_changed" …). */
  reject_code?: string
  order_id?: ID
  order_number?: string
  payment_method?: string
  ip?: string
  user_agent?: string
  /** What the customer was shown and sent: lines, prices, totals, district, payment method. */
  payload: Record<string, unknown>
  submitted_at: Timestamp
}

/** A shopper's consent to the shop's policies before paying online: the versions agreed to (BUG-0600). */
export interface CheckoutConsent {
  id: ID
  link_id: ID
  submission_id?: ID
  order_id?: ID
  /** `checkout_submit` (with the order) or `advance_pay` (the advance-fee page, before shield's pay). */
  context: 'checkout_submit' | 'advance_pay'
  payment_method?: string
  policies: PolicyVersion[]
  /** The shopper fraud-check notice version the page showed (D-1686); absent when it showed none. */
  network_notice_version?: string
  ip?: string
  user_agent?: string
  created_at: Timestamp
}

export interface CheckoutLinkDetail extends CheckoutLink {
  submissions: CheckoutSubmission[]
  /** Newest first. Absent from servers before 2026-12-19. */
  consents?: CheckoutConsent[]
}

export interface CreateLinkInput {
  /** `checkout` (default) or `order_status`. Advance-fee and live links are issued by shield and live. */
  purpose?: 'checkout' | 'order_status'
  /** A prefilled cart (checkout). Give a cart or a draft `order_id`, not both. */
  cart?: CartLine[]
  /** A draft order to confirm (checkout) or any order to track (order_status). */
  order_id?: ID
  contact_id?: ID
  channel?: LinkChannel
  /** 0 / omitted: the `link_ttl_hours` setting. Capped by `max_link_ttl_hours`. */
  ttl_minutes?: number
  conversation_id?: string
  campaign_id?: string
  ad_id?: string
  post_id?: string
  note?: string
}

export interface CreatedLink {
  link: CheckoutLink
  /** The shareable URL (also `link.url`). */
  url: string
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

/** Counts of the checkout (cart) links created in a window. */
export interface Funnel {
  issued: number
  opened: number
  submitted: number
  expired: number
  revoked: number
}

export interface FunnelRow extends Funnel {
  /** A purpose, a channel, or a day of `timezone` (YYYY-MM-DD) depending on the breakdown. */
  key: string
}

/** Ratios in [0, 1]; null when the denominator is zero. */
export interface FunnelRates {
  /** opened / issued */
  open_rate: number | null
  /** submitted / opened */
  submit_rate: number | null
  /** submitted / issued */
  conversion_rate: number | null
}

export interface CheckoutStats {
  /** Dates of `timezone`, inclusive. */
  from: string
  to: string
  /** IANA zone the days are counted in: the workspace's (Asia/Dhaka in Bangladesh; BUG-1043). */
  timezone?: string
  days: number
  funnel: Funnel
  rates: FunnelRates
  by_purpose: FunnelRow[]
  by_channel: FunnelRow[]
  /** One row per day of the window (`timezone`), zero rows included. */
  daily: FunnelRow[]
  submissions: { accepted: number; rejected: number; reject_codes: Record<string, number> }
  /** Median minutes from link creation to submission (null when none). */
  median_minutes_to_submit: number | null
  /** Links that can still be used right now. */
  active_links: number
  /** Pay-first orders created in the window by state. */
  online_payments: Record<string, number>
}

/**
 * The checkout settings a workspace changes itself (`PUT /v1/checkout/settings`, `checkout.settings.manage`). Every
 * other key is operator-only (403 `setting_operator_only`).
 */
export interface MerchantCheckoutSettings {
  /** The small "Powered by owletly" line on shopper pages (D-587: on by default, the merchant may turn it off). */
  show_powered_by?: boolean
}

/** The effective checkout settings (ops edits them per workspace; the manifest schema is the source of truth). */
export interface CheckoutSettings {
  link_ttl_hours: number
  order_status_ttl_hours: number
  advance_fee_link_ttl_hours: number
  max_link_ttl_hours: number
  allow_qty_edit: boolean
  max_qty_per_line: number
  max_cart_lines: number
  payment_methods: PaymentMethod[]
  require_address_area: boolean
  public_base_url: string
  link_path_prefix: string
  merchant_name: string
  logo_color: string
  /** "Powered by owletly" footer on shopper pages (default true; the merchant may turn it off). */
  show_powered_by?: boolean
  /** Per link and client IP: another holder of the link cannot use up the customer's budget (429 `rate_limited`). */
  submit_attempts_per_hour: number
  /** Per link and client IP. */
  quote_requests_per_hour: number
  status_poll_seconds: number
  purge_after_days: number
  /** Offer bKash / Nagad as legacy "pay in advance" choices (shield's advance flow) where online payments do not serve them. */
  legacy_wallet_methods: boolean
  /** Minutes added to the payment attempt's lifetime for the pay-first stock hold. */
  online_hold_grace_minutes: number
}

// ── the shop's details and policies on its pages (BUG-0600) ──

/** The seller as the shop's pages present it ('' = not given). */
export interface ShopDetails {
  legal_name: string
  address: string
  phone: string
  email: string
  updated_by?: string
  updated_at?: Timestamp
}

export type ShopDetailsInput = Pick<ShopDetails, 'legal_name' | 'address' | 'phone' | 'email'>

/** One published version of a policy. */
export interface ShopPolicy {
  kind: PolicyKind
  version: number
  body: string
  source: 'own' | 'template'
  published_by?: string
  published_at: Timestamp
}

export type ShopChecklistKey = 'legal_name' | 'address' | 'phone' | 'email' | 'identity_number' | `policy.${PolicyKind}`

export interface ShopChecklistItem {
  key: ShopChecklistKey
  done: boolean
  /** Where it is set: checkout (these endpoints) or shield (`merchant_identity_type` / `_number`, PUT /v1/shield/settings). */
  module: 'checkout' | 'shield'
}

/** GET /v1/checkout/shop (and the answer of every change to it). */
export interface ShopView {
  /** The trading name the pages show (`merchant_name`, else the workspace's name). */
  seller_name: string
  details: ShopDetails
  identity: { type: string; number: string }
  /** The published one of each kind. */
  policies: ShopPolicy[]
  checklist: ShopChecklistItem[]
  complete: boolean
  /** Bangladesh: the card contingency's SSLCommerz card is offered at checkout only while `complete`. */
  card_needs_complete: boolean
  /** The workspace's country pack (absent from servers before 2026-12-19). */
  country?: string
  /**
   * Its sellers must show a business registration number (Bangladesh), so the checklist has `identity_number`.
   * Elsewhere the number is not asked for. Absent from servers before 2026-12-19 (then treat it as true).
   */
  identity_required?: boolean
}

export interface PublishPolicyInput {
  body: string
  /** `template` when it started from GET …/shop/templates. Default `own`. */
  source?: 'own' | 'template'
  /** The merchant confirms it read the text and that it is the shop's policy (required: 422 `review_required`). */
  reviewed: boolean
}

/** Plain starting texts filled with the shop's details; every `[[blank]]` must be filled before publishing (422 `template_blanks_left`). */
export interface PolicyTemplates {
  lang: 'en' | 'bn'
  templates: Array<{ kind: PolicyKind; body: string; blanks: number }>
}

/** What the console needs to build its "new link" form. */
export interface CheckoutMeta {
  purposes: LinkPurpose[]
  creatable_purposes: Array<'checkout' | 'order_status'>
  payment_methods: PaymentMethod[]
  settings: CheckoutSettings
  vouchers_enabled: boolean
  /** Origin links are built on (setting `public_base_url`, else the platform default). */
  base_url: string
  districts: District[]
  divisions: Division[]
  /** What a cart link's page offers right now (country pack, `payment_methods`, ready online providers). */
  payment: PublicPayment
}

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
