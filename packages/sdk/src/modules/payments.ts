/**
 * payments — online payments (ADR-0021 Flow B): a shopper pays the MERCHANT for a prepaid order or an advance fee,
 * straight into the merchant's own account (bKash merchant account in Bangladesh, Stripe Connect elsewhere). Owletly
 * never holds the money and never sees card data: card entry happens only on the provider-hosted page.
 * Server: services/core/internal/modules/payments · port: services/core/internal/contracts/payments.go ·
 * docs: kb/architecture/modules/payments.md.
 *
 * Rails follow the workspace's country pack: Bangladesh = bKash (cash on delivery stays the default and needs no
 * provider; no cards for Bangladeshi shoppers at launch), every other country = Stripe-hosted Checkout (cards).
 * A provider takes payments only when it is `available` (pack), `enabled` (settings, not killed) and `ready`
 * (bKash credentials / Stripe connected account able to take charges / simulator mode).
 *
 * Access: reads need `payments.read` (every role incl. viewer); providers, settings, payment requests and cancels
 * need `payments.manage`; refunds need `payments.refund` (admin, owner).
 *
 * Payments never complete in the console or the shop: an attempt is paid only after Owletly verified it with the
 * provider (signed webhook or a server-side pull). The payer is sent to `next_action.url` (the provider page, or
 * the simulator's TEST page in development) and comes back through `/public/v1/payments/return/{token}`, which
 * pulls the provider and redirects to the attempt's `return_url` with `?status=&payment_attempt=` — a hint, not
 * proof: poll `publicStatus` or refetch the attempt. `mode` `simulator` / `test` must show a clear TEST badge.
 * Money is `{minor, currency}`, never floats. Secrets are write-only: responses show them masked ("••••••••1234").
 */
import type { PageParams, RequestOptions, OwletlyClient } from '../client'
import type { Currency, ID, MoneyValue, Page, Timestamp } from '../types'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent
const API = '/v1/payments'
const PUBLIC = '/public/v1/payments'

// ── enums ────────────────────────────────────────────────────────────────────────────────────

/**
 * Payment-kind adapters a country pack can offer. Since 2026-12-02 the Bangladesh pack lists `bkash` AND `nagad`
 * (`NagadProviderName`) as first-class providers, both enabled by default (founders' decision 2026-12-02), each ready
 * once the merchant's own credentials are saved (or in simulator mode); kill flags `payments.provider.<name>.enabled`.
 * Nagad is typed separately so existing exhaustive label maps keep compiling; provider lists contain it — use
 * `AnyPaymentProvider` where both appear.
 */
export type PaymentProviderName = 'bkash' | 'stripe'
/** Nagad (Bangladesh): first-class next to bKash, enabled by default; refunds are manual (`refund_mode: 'manual'`). */
export type NagadProviderName = 'nagad'
/** Every provider name a server may return outside the dormant Bangladesh card contingency. */
export type AnyPaymentProvider = PaymentProviderName | NagadProviderName
/**
 * SSLCommerz (Bangladesh): the CARD CONTINGENCY of D-585 / D-586 (founders 2026-12-03), built dormant. The merchant's
 * own SSLCommerz store takes Visa / Mastercard (method `card`) on SSLCommerz's hosted page; Owletly never holds the money.
 * Offered to Bangladeshi workspaces only while the operator switch `payments.bd_card_contingency` is on — otherwise
 * listed with reason `contingency_off` (`ContingencyReason`); never listed outside Bangladesh. Refunds go through the
 * API and stay `pending` until SSLCommerz reports them done. Typed separately (like Nagad) so exhaustive label maps
 * keep compiling; provider lists may contain it — use `AnyProviderName` where it can appear. From 2026-12-03.
 */
export type SSLCommerzProviderName = 'sslcommerz'
/** Every provider name a server may return, including the dormant card contingency's. From 2026-12-03. */
export type AnyProviderName = AnyPaymentProvider | SSLCommerzProviderName
/** Why a contingency provider cannot be used: its operator switch is off. From 2026-12-03 (typed apart from `ProviderReason`). */
export type ContingencyReason = 'contingency_off'
/**
 * The Stripe connected account is not the merchant's own full Stripe account (a legacy Express test account): Owletly never
 * charges on it; `connectStripe` again creates the merchant's own (D-587). From 2026-12-03 (typed apart from
 * `ProviderReason`).
 */
export type ConnectReason = 'reconnect_required'
/**
 * The country pack offers the provider, but Owletly's operations team has withheld it for this workspace (a provider
 * override, `PaymentSettings.override`). From 2026-12-18 (BUG-0481; typed apart from `ProviderReason`).
 */
export type OverrideReason = 'operator_override'
/**
 * An operator's override of the workspace's payment providers (ADR-0021 §3; founders' default of 2026-12-18, BUG-0481).
 * It only ever narrows what the country pack offers: `providers` are the ones the workspace keeps, `withheld` the pack's
 * providers it takes away now (listed with reason `operator_override`). Payments already started still finish. The
 * operator is never named to the merchant. Inactive (`active: false`): none, the country pack decides.
 */
export interface ProviderOverride {
  active: boolean
  providers: AnyProviderName[]
  withheld: AnyProviderName[]
  /** Why, as the operator wrote it for the workspace's owners. */
  reason?: string
  set_at?: Timestamp
}
/**
 * Owletly's role on a rail, for the merchant (founders' rule D-587, 2026-12-03): the business owner holds its own provider
 * account, is the seller and merchant of record and receives every shopper's payment directly; Owletly provides the
 * software only and takes no cut. Show `notice` as is.
 */
export interface Relationship {
  account_holder: 'merchant'
  seller: 'merchant'
  /** Always false: no application fee, split or commission. */
  owletly_takes_cut: false
  /** `stripe_full`: the merchant's own full Stripe Dashboard; `provider_panel`: the provider's merchant panel. */
  dashboard: 'stripe_full' | 'provider_panel'
  dashboard_url?: string
  notice: string
}
/** The operator flag of the Bangladesh card contingency (default off). */
export const BD_CARD_CONTINGENCY_FLAG = 'payments.bd_card_contingency'
/** SSLCommerz page channels (`credentials.sslcommerz.channels`): auto = cards only while bKash or Nagad direct works. */
export type SSLCommerzChannels = 'auto' | 'cards' | 'all'
/**
 * How a provider's payments are refunded: `api` (Owletly sends it), or `manual` (Nagad has no refund API: the merchant
 * refunds in the provider's merchant panel, then confirms the pending manual refund in Owletly with its reference).
 */
export type RefundMode = 'api' | 'manual'
/** `simulator` and `test` move no real money (show a TEST badge); `live` is gated by ops (payments.live_mode). */
export type PaymentMode = 'simulator' | 'test' | 'live'
export type PaymentPurpose = 'order_prepayment' | 'advance_fee'
/** The ADR-0021 state machine (+ `cancelled`: the payer gave up or the attempt was cancelled). */
export type PaymentStatus =
  | 'created'
  | 'requires_action'
  | 'authorised'
  | 'captured'
  | 'partially_refunded'
  | 'refunded'
  | 'disputed'
  | 'failed'
  | 'expired'
  | 'voided'
  | 'cancelled'
/** Why a provider cannot take a new payment. */
export type ProviderReason =
  | 'not_in_country_pack'
  | 'disabled_for_tenant'
  | 'provider_killed'
  | 'credentials_missing'
  | 'onboarding_incomplete'
  | 'live_mode_gated'
  | 'platform_not_configured'
  | 'disconnected'
export type ProviderAccountStatus = 'pending' | 'active' | 'restricted' | 'disabled'
export type RefundStatus = 'pending' | 'succeeded' | 'failed'
export type DisputeStatus = 'open' | 'won' | 'lost' | 'closed'
export type WebhookStatus = 'received' | 'processed' | 'ignored' | 'failed'
/** Checkout methods (country pack): cash on delivery needs no provider. */
export type CheckoutMethod = 'cod' | 'bkash' | 'nagad' | 'card'

/** bKash tokenized checkout APIs (credentials.bkash.api_version; BUG-0501). */
export type BkashAPIVersion = 'v1.2.0-beta' | 'v2'

/**
 * Where the workspace's bKash IPN subscription stands (from 2026-12-19, review of BUG-0501). bKash's setup sends AWS SNS's
 * one-time subscription confirmation, often before the merchant has the topic: Owletly holds it (`held`) and confirms
 * it when the merchant saves that topic, within two days of `received_at` (`expires_at`; later it is `expired` and bKash
 * has to send it again). `other_topic`: the confirmation names another topic than the saved one. `awaiting_confirmation`:
 * a topic is saved and no confirmation has come. `failed`: confirming it failed (`error`; saving again retries).
 * `simulator`: no IPN in simulator mode.
 */
export type BkashIPNStatus = 'off' | 'held' | 'other_topic' | 'awaiting_confirmation' | 'confirmed' | 'failed' | 'expired' | 'simulator'

export interface BkashIPNSubscription {
  status: BkashIPNStatus
  /** The topic the confirmation was for (held, other_topic, confirmed, failed, expired). */
  topic_arn?: string
  received_at?: Timestamp
  confirmed_at?: Timestamp
  /** Until when a held confirmation can still be confirmed. */
  expires_at?: Timestamp
  error?: string
}

export const PAID_STATUSES: readonly PaymentStatus[] = ['captured', 'partially_refunded', 'disputed']
export const OPEN_STATUSES: readonly PaymentStatus[] = ['created', 'requires_action', 'authorised']
export const FINAL_STATUSES: readonly PaymentStatus[] = ['failed', 'expired', 'voided', 'refunded', 'cancelled']

// ── resources ────────────────────────────────────────────────────────────────────────────────

export interface NextAction {
  type: 'redirect' | 'none'
  /** Provider-hosted page (Stripe Checkout, bKash) or the simulator's TEST page. */
  url?: string
}

export interface ProviderCapabilities {
  auth_capture: boolean
  confirm_required: boolean
  void: boolean
  recurring: boolean
  three_ds: boolean
  refund_partial: boolean
  settlements: boolean
  signed_webhooks: boolean
  connected_accounts: boolean
  hosted_checkout: boolean
  methods: CheckoutMethod[]
  currencies: Currency[] | null
}

/**
 * The merchant's own account on one rail (bKash / Nagad credentials, an SSLCommerz store, or a Stripe connected account
 * that is the merchant's OWN full Stripe account — Standard controller properties, D-587; from 2026-12-03 an account
 * that is not, such as a legacy Express test account, is refused: `status: 'restricted'`, `last_error:
 * 'account_not_merchant_owned'`, provider reason `reconnect_required`).
 */
export interface ProviderAccount {
  id: ID
  provider: PaymentProviderName
  mode: PaymentMode
  status: ProviderAccountStatus
  /** Stripe connected account `acct_…` (not a secret). */
  external_account_id?: string
  charges_enabled: boolean
  payouts_enabled: boolean
  details_submitted: boolean
  capabilities: Partial<ProviderCapabilities>
  /** Onboarding fields Stripe still needs (names only). */
  requirements: string[]
  country?: string
  default_currency?: Currency
  connected_at?: Timestamp
  disconnected_at?: Timestamp
  last_synced_at?: Timestamp
  last_error?: string
  created_at: Timestamp
  updated_at: Timestamp
  version: number
}

export interface PaymentProvider {
  name: PaymentProviderName
  /** Offered by the workspace's country pack. */
  available: boolean
  /** Enabled in settings and not killed. */
  enabled: boolean
  /** Credentials present / connected account can take charges / simulator mode. */
  ready: boolean
  /** The pack's default provider (used when a payment names none). */
  default: boolean
  mode: PaymentMode
  methods: CheckoutMethod[]
  reason?: ProviderReason
  /** The per-provider kill switch (payments.provider.<name>.enabled) is engaged by ops. */
  killed: boolean
  capabilities?: ProviderCapabilities
  account?: ProviderAccount
  /** No real money moves (simulator or test mode): show a TEST badge. */
  test: boolean
  /** From 2026-12-02. */
  refund_mode?: RefundMode
  /**
   * A provider of the country pack's dormant contingency (Bangladesh: `sslcommerz`), offered only while the operator
   * switch `payments.bd_card_contingency` is on (else `reason: 'contingency_off'`). From 2026-12-03.
   */
  contingency?: boolean
  /** Who holds the account and who the shopper pays (D-587). From 2026-12-03. */
  relationship?: Relationship
}

export interface PaymentMethodInfo {
  type: string
  brand?: string
  last4?: string
  exp_month?: number
  exp_year?: number
}

export interface SettlementView {
  gross: MoneyValue
  fee: MoneyValue
  net: MoneyValue
  exchange_rate?: string
}

export interface PaymentAttempt {
  id: ID
  /** 1, 2, … per (purpose, ref). */
  number: number
  purpose: PaymentPurpose
  ref_type: string
  ref_id: ID
  provider: PaymentProviderName
  mode: PaymentMode
  provider_ref?: string
  provider_payment_id?: string
  provider_charge_id?: string
  status: PaymentStatus
  amount: MoneyValue
  amount_captured: MoneyValue
  amount_refunded: MoneyValue
  amount_dispute_lost: MoneyValue
  amount_refundable: MoneyValue
  fee?: MoneyValue
  /** Always zero: Owletly takes no cut of a shopper's payment (D-587). Kept for compatibility. */
  application_fee: MoneyValue
  net?: MoneyValue
  settlement?: SettlementView
  next_action: NextAction
  payment_method?: PaymentMethodInfo
  description: string
  return_url: string
  cancel_url?: string
  failure_code?: string
  failure_message?: string
  expires_at?: Timestamp
  authorised_at?: Timestamp
  captured_at?: Timestamp
  finished_at?: Timestamp
  last_synced_at?: Timestamp
  /** Money the provider captured after Owletly had closed the attempt (recorded, flagged for review). */
  late_capture: boolean
  created_by?: string
  created_at: Timestamp
  updated_at: Timestamp
  version: number
}

export interface PaymentRefund {
  id: ID
  attempt_id: ID
  seq: number
  provider_refund_id?: string
  amount: MoneyValue
  status: RefundStatus
  /**
   * `provider`: made in the provider's dashboard, found by a pull. `manual` (from 2026-12-02): a provider without a
   * refund API (Nagad) — `pending` until the merchant confirms it with the provider's reference (`external_ref`).
   */
  origin: 'owletly' | 'provider' | 'manual'
  /**
   * The provider's reference of a confirmed manual refund (e.g. the Nagad transaction id). Sent by the API since
   * 2026-12-12 (before, only as `provider_refund_id`, which manual refunds still carry too).
   */
  external_ref?: string
  reason: string
  failure_code?: string
  requested_by?: string
  created_at: Timestamp
  updated_at: Timestamp
  completed_at?: Timestamp
}

export interface PaymentDispute {
  id: ID
  attempt_id: ID
  provider: PaymentProviderName
  provider_dispute_id: string
  status: DisputeStatus
  provider_status: string
  reason: string
  amount: MoneyValue
  opened_at: Timestamp
  closed_at?: Timestamp
  updated_at: Timestamp
}

export interface WebhookEvent {
  id: ID
  provider: string
  event_id: string
  type: string
  provider_type: string
  /** false: an unsigned hint (bKash) that Owletly verified by pulling. */
  verified: boolean
  account?: string
  object_ref?: string
  attempt_id?: ID
  /** SHA-256 of the body: raw payloads are never stored. */
  payload_digest: string
  status: WebhookStatus
  error?: string
  process_count: number
  received_at: Timestamp
  processed_at?: Timestamp
}

export interface AttemptDetail extends PaymentAttempt {
  /** `manual` for Nagad payments (from 2026-12-02). */
  refund_mode?: RefundMode
  refunds: PaymentRefund[]
  disputes: PaymentDispute[]
  webhooks: WebhookEvent[]
}

export interface SettlementLine {
  line_no: number
  type: 'charge' | 'refund' | 'dispute' | 'fee' | 'adjustment'
  attempt_id?: ID
  payment_ref?: string
  source_ref?: string
  gross: MoneyValue
  fee: MoneyValue
  net: MoneyValue
}

export interface Settlement {
  id: ID
  provider: PaymentProviderName
  provider_settlement_id: string
  status: string
  gross: MoneyValue
  fees: MoneyValue
  net: MoneyValue
  arrival_date?: Timestamp
  provider_created_at?: Timestamp
  line_count: number
  recorded_at: Timestamp
  lines?: SettlementLine[]
}

export interface ProviderStats {
  provider: PaymentProviderName
  currency: Currency
  attempts: number
  paid: number
  failed: number
  volume: MoneyValue
  refunded: MoneyValue
  dispute_lost: MoneyValue
  fees: MoneyValue
  application_fees: MoneyValue
  net: MoneyValue
  /** 0..1 */
  conversion_rate: number
  /** refunded ÷ volume, 0..1 */
  refund_rate: number
}

export interface PaymentStats {
  from: Timestamp
  to: Timestamp
  attempts: number
  by_status: Partial<Record<PaymentStatus, number>>
  by_provider: ProviderStats[]
  open_disputes: number
  settlements: { provider: PaymentProviderName; count: number; net: MoneyValue; fees: MoneyValue }[]
}

/** Secrets come back masked; send a masked value back unchanged to keep it. */
export interface PaymentSettings {
  /**
   * The merchant's own choice: the stored list, or the country pack's defaults while unset (Bangladesh: bkash). May
   * contain `nagad`. An operator `override` does not change it: a withheld provider listed here is not usable until the
   * override is cleared (since 2026-12-18, BUG-0481).
   */
  providers_enabled: PaymentProviderName[]
  /** True while no layer sets providers_enabled (the pack's defaults apply). From 2026-12-02. */
  providers_enabled_default?: boolean
  attempt_ttl_minutes: number
  /** Operator-only and always 0: capped at 0 by D-587 (Owletly takes no cut of buyer payments). */
  platform_fee_bps: number
  statement_descriptor: string
  /** Operator-only. */
  return_base_url: string
  /** Operator-only. */
  connect_return_url: string
  credentials: {
    bkash: {
      app_key: string
      app_secret: string
      username: string
      password: string
      /** Operator-only. */
      base_url: string
      mode: 'test' | 'live'
      complete: boolean
      /**
       * The bKash API Owletly speaks for the workspace (an operator-only platform setting; BUG-0501): `v1.2.0-beta`
       * (default) or `v2`. `api_validated` is false while the API has not been run against bKash's sandbox (v2 today).
       */
      api_version?: BkashAPIVersion
      api_validated?: boolean
      /** The AWS SNS topic bKash's Instant Payment Notification comes from (the merchant's); '' = IPN off. */
      ipn_topic_arn?: string
      /** The workspace's IPN listener URL to give bKash ('' without a public base URL). */
      ipn_url?: string
      /** Whether bKash's IPN subscription confirmation came and was confirmed (from 2026-12-19). */
      ipn_subscription?: BkashIPNSubscription
    }
    /** Added 2026-12-02 (Nagad, first-class, enabled by default). `merchant_private_key` comes back masked. */
    nagad?: {
      merchant_id: string
      merchant_number: string
      merchant_private_key: string
      pg_public_key: string
      /** Operator-only. */
      base_url: string
      mode: 'test' | 'live'
      complete: boolean
    }
    /**
     * Bangladesh only (card contingency, from 2026-12-03): the merchant's own SSLCommerz store. `available` is false
     * while the operator switch is off (writes are then refused with 422 `provider_unavailable`). `store_passwd`
     * comes back masked.
     */
    sslcommerz?: {
      store_id: string
      store_passwd: string
      channels: SSLCommerzChannels
      /** Operator-only. */
      base_url: string
      mode: 'test' | 'live'
      complete: boolean
      available: boolean
    }
  }
  /**
   * The team's platform Stripe account (never its keys). `stripe_missing` names the server environment variables it
   * still lacks (`OWLETLY_STRIPE_SECRET_KEY`, `OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET`; D-1676), so an operator knows
   * what to add to `.env` — absent when nothing is missing. From 2026-12-22 (CRED-2).
   */
  platform: {
    stripe_configured: boolean
    stripe_mode: 'test' | 'live'
    stripe_publishable_key?: string
    stripe_missing?: string[]
  }
  operator_only: string[]
  pack: {
    code: string
    country: string
    providers: PaymentProviderName[]
    default_provider: PaymentProviderName
    methods: CheckoutMethod[]
    /** Providers enabled while providers_enabled is unset (Bangladesh: bkash, nagad). From 2026-12-02. */
    enabled_by_default?: AnyPaymentProvider[]
    /** The pack's dormant contingency providers (Bangladesh: sslcommerz). From 2026-12-03. */
    gated?: SSLCommerzProviderName[]
    /** The contingency switch is on: the gated providers are also in `providers` (and `card` in `methods`). */
    contingency?: boolean
  }
  /** The operator's provider override (`pack` above is already narrowed by it). From 2026-12-18 (BUG-0481). */
  override?: ProviderOverride
}

/** What a merchant may write (partial; null removes a workspace override). */
export interface PaymentSettingsPatch {
  providers_enabled?: PaymentProviderName[] | null
  attempt_ttl_minutes?: number | null
  statement_descriptor?: string | null
  credentials?: {
    bkash?: Partial<Record<'app_key' | 'app_secret' | 'username' | 'password', string | null>> & {
      mode?: 'test' | 'live' | null
      /** An AWS SNS topic ARN (arn:aws:sns:…); null removes it (IPN off). From 2026-12-18 (BUG-0501). */
      ipn_topic_arn?: string | null
    }
    nagad?: Partial<Record<'merchant_id' | 'merchant_number' | 'merchant_private_key' | 'pg_public_key', string | null>> & {
      mode?: 'test' | 'live' | null
    }
    /** Only while the card contingency is on for the workspace (else 422 `provider_unavailable`). From 2026-12-03. */
    sslcommerz?: Partial<Record<'store_id' | 'store_passwd', string | null>> & {
      channels?: SSLCommerzChannels | null
      mode?: 'test' | 'live' | null
    }
  }
}

export interface ConnectResult {
  account: ProviderAccount
  /** Stripe-hosted onboarding (or the simulator's TEST onboarding page); short-lived. */
  onboarding_url: string
  expires_at: Timestamp
  test: boolean
  /** The merchant's own full Stripe account; the merchant is the seller; Owletly takes no cut (D-587). From 2026-12-03. */
  relationship?: Relationship
  /**
   * The account this connect replaced: a refused (not merchant-owned) one (from 2026-12-03), or one recorded in the other
   * environment, a Stripe account while payments are simulated or a simulated one with Stripe (from 2026-12-13).
   */
  replaced_account_id?: string
}

/**
 * POST /v1/payments/providers/stripe/link (founders' C-15 option 2, from 2026-12-07): link the merchant's EXISTING Stripe
 * account instead of creating a new one. Send the browser to `authorize_url` (Stripe's Connect page; in simulator mode it
 * returns at once). Stripe sends the merchant back through Owletly to the console's connect page with
 * `?stripe=link&result=linked|not_merchant_owned|declined|failed|disabled|unavailable`. Only the merchant's own Standard
 * account is kept (D-587); refetch the providers afterwards.
 */
export interface LinkResult {
  authorize_url: string
  expires_at: Timestamp
  test: boolean
  relationship?: Relationship
}

/**
 * `?result=` on the console's connect page after linking an existing Stripe account. `unavailable` (from 2026-12-18,
 * BUG-0481): Stripe stopped being offered to the workspace while the merchant was on Stripe (an operator override
 * withholds it), so nothing was linked.
 */
export type StripeLinkResult = 'linked' | 'not_merchant_owned' | 'declined' | 'failed' | 'disabled' | 'unavailable'

export interface AttemptFilter extends PageParams {
  /** Comma-separated statuses. */
  status?: string
  provider?: PaymentProviderName
  purpose?: PaymentPurpose
  ref_type?: string
  ref_id?: ID
  /** RFC 3339 or YYYY-MM-DD. */
  from?: string
  to?: string
}

export interface CreatePaymentLink {
  /** A sales order: the amount is computed from it (total minus what is already paid online). */
  ref_id: ID
  ref_type?: 'sales.order'
  purpose?: 'order_prepayment'
  /** "" = the pack default. */
  provider?: PaymentProviderName
  return_url: string
  cancel_url?: string
  description?: string
  /** Optional cross-check: a different amount is refused (422 amount_mismatch), never used. */
  amount?: MoneyValue
}

/** A waiting page's view of an attempt (public, no PII). */
export interface PublicPaymentStatus {
  attempt_id: ID
  status: PaymentStatus
  paid: boolean
  final: boolean
  amount: MoneyValue
  provider: PaymentProviderName
  test: boolean
}

/** The simulator TEST page (apps/checkout `/pay/sim/:token`), shared by payments and billing sessions. */
export interface SimPage {
  token: string
  /**
   * `invoice` (from 2026-12-03): a billing renewal waiting for the customer's 3-D Secure confirmation. `portal` (from
   * 2026-12-12): the billing portal's stand-in, with no outcomes; `redirect_url` is the way back.
   */
  kind: 'payment' | 'subscription' | 'onboarding' | 'invoice' | 'portal'
  provider: string
  owner: 'payments' | 'billing'
  status: string
  amount: MoneyValue
  description?: string
  price?: { code: string; name: string; amount: MoneyValue; interval: 'month' | 'year'; interval_count: number }
  trial_days?: number
  methods: CheckoutMethod[]
  merchant?: string
  /**
   * Where to send the payer once finished ("" while open). Always the way back on a `portal` page; on an `onboarding`
   * link past its expiry (`status: 'expired'`, from 2026-12-18), the refresh URL that leads to a new link.
   */
  redirect_url?: string
  expires_at: Timestamp
  outcomes: SimOutcome[]
  test: true
  notice: string
  finished: boolean
  mode: 'simulator'
}
export type SimOutcome = 'approve' | 'decline' | 'cancel'

// ── calls ────────────────────────────────────────────────────────────────────────────────────

export const payments = {
  /** Providers with pack availability, enablement, readiness and mode (pack default first). */
  listProviders: (c: OwletlyClient, opts?: Opts) =>
    c.get<{ data: PaymentProvider[]; simulated: boolean }>(`${API}/providers`, opts),
  /** Enable / disable a provider (validated against the country pack; 422 provider_unavailable otherwise). */
  enableProvider: (c: OwletlyClient, name: AnyPaymentProvider, opts?: Opts) =>
    c.post<{ data: PaymentProvider[]; simulated: boolean }>(`${API}/providers/${enc(name)}/enable`, undefined, opts),
  disableProvider: (c: OwletlyClient, name: AnyPaymentProvider, opts?: Opts) =>
    c.post<{ data: PaymentProvider[]; simulated: boolean }>(`${API}/providers/${enc(name)}/disable`, undefined, opts),
  /**
   * Stripe Connect: create/reuse the merchant's own full Stripe account (Standard controller properties, D-587) and get a
   * Stripe-hosted onboarding link (send the browser there). A refused account (`reconnect_required`) is replaced.
   */
  connectStripe: (c: OwletlyClient, opts?: Opts) => c.post<ConnectResult>(`${API}/providers/stripe/connect`, undefined, opts),
  /** Link the merchant's existing Stripe account (Stripe Connect OAuth; see `LinkResult`). 503 `stripe_link_disabled` when switched off. */
  linkStripe: (c: OwletlyClient, opts?: Opts) => c.post<LinkResult>(`${API}/providers/stripe/link`, undefined, opts),
  /**
   * Refresh the connected account from Stripe (after onboarding returns). 409 `account_other_environment` when the
   * account was recorded in the other environment (simulated vs Stripe): connect Stripe again to replace it.
   */
  stripeStatus: (c: OwletlyClient, opts?: Opts) => c.get<ProviderAccount>(`${API}/providers/stripe/status`, opts),
  disconnectStripe: (c: OwletlyClient, opts?: Opts) => c.delete<ProviderAccount>(`${API}/providers/stripe/connect`, opts),

  getSettings: (c: OwletlyClient, opts?: Opts) => c.get<PaymentSettings>(`${API}/settings`, opts),
  /** 403 setting_operator_only / setting_global_only for keys only ops may change. */
  updateSettings: (c: OwletlyClient, patch: PaymentSettingsPatch, opts?: Opts) => c.put<PaymentSettings>(`${API}/settings`, patch, opts),

  listAttempts: (c: OwletlyClient, filter?: AttemptFilter, opts?: Opts) => c.page<PaymentAttempt>(`${API}/attempts`, filter, opts),
  getAttempt: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<AttemptDetail>(`${API}/attempts/${enc(id)}`, opts),
  /** A payment request for a sales order (send `next_action.url` to the shopper). */
  createPaymentLink: (c: OwletlyClient, input: CreatePaymentLink, opts?: Opts) =>
    c.post<PaymentAttempt>(`${API}/attempts`, input, { idempotencyKey: true, ...opts }),
  cancelAttempt: (c: OwletlyClient, id: ID, reason?: string, opts?: Opts) =>
    c.post<PaymentAttempt>(`${API}/attempts/${enc(id)}/cancel`, reason ? { reason } : undefined, opts),
  /** Pull the provider's record now. */
  syncAttempt: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<AttemptDetail>(`${API}/attempts/${enc(id)}/sync`, undefined, opts),
  /**
   * Refund (amount omitted = everything still refundable). 201 succeeded, 202 pending at the provider;
   * 422 refund_exceeds_captured / payment_not_refundable, 409 refund_in_progress, 503 refunds_disabled. bKash's own
   * refusals (since 2026-12-12; also the refund's failure_code): 422 refund_window_closed (past bKash's 60-day refund
   * window: refund outside Owletly), insufficient_provider_balance (the merchant's bKash collection balance is too low:
   * add funds, then refund again), payment_rejected (another refusal, with bKash's message).
   */
  refund: (c: OwletlyClient, id: ID, input: { amount?: MoneyValue; reason?: string } = {}, opts?: Opts) =>
    c.post<PaymentRefund>(`${API}/attempts/${enc(id)}/refund`, input, { idempotencyKey: true, ...opts }),
  /**
   * A pending MANUAL refund (Nagad) was made in the provider's merchant panel: record it with the provider's
   * reference (payments.payment.refunded follows: books, sales and shield apply it). Idempotent: a refund already
   * succeeded (a double submit, or a provider pull settled it first) is returned as it is, without this reference. 409
   * `refund_not_manual_pending` for any other refund, also when a cancel settled it first (since 2026-12-12).
   * From 2026-12-02.
   */
  confirmManualRefund: (c: OwletlyClient, refundId: ID, input: { external_ref: string; note?: string }, opts?: Opts) =>
    c.post<PaymentRefund>(`${API}/refunds/${enc(refundId)}/confirm`, input, { idempotencyKey: true, ...opts }),
  /**
   * A pending manual refund will not be made (the payment stays refundable). Idempotent. 409
   * `refund_not_manual_pending` for any other refund, also when a confirm settled it first (since 2026-12-12).
   * From 2026-12-02.
   */
  cancelManualRefund: (c: OwletlyClient, refundId: ID, input: { reason: string }, opts?: Opts) =>
    c.post<PaymentRefund>(`${API}/refunds/${enc(refundId)}/cancel`, input, { idempotencyKey: true, ...opts }),

  listSettlements: (c: OwletlyClient, params?: PageParams & { provider?: PaymentProviderName }, opts?: Opts) =>
    c.page<Settlement>(`${API}/settlements`, params, opts),
  getSettlement: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Settlement>(`${API}/settlements/${enc(id)}`, opts),
  listDisputes: (c: OwletlyClient, params?: PageParams & { status?: DisputeStatus }, opts?: Opts) =>
    c.get<Page<PaymentDispute>>(`${API}/disputes`, { ...opts, query: params }),
  listWebhookEvents: (c: OwletlyClient, params?: PageParams & { attempt_id?: ID }, opts?: Opts) =>
    c.get<Page<WebhookEvent>>(`${API}/webhook-events`, { ...opts, query: params }),
  stats: (c: OwletlyClient, range?: { from?: string; to?: string }, opts?: Opts) =>
    c.get<PaymentStats>(`${API}/stats`, { ...opts, query: range }),

  // public (no credential)
  /** Waiting page: poll until `final` or `paid` (pulls the provider at most every 10 s). */
  publicStatus: (c: OwletlyClient, returnToken: string, opts?: Opts) =>
    c.get<PublicPaymentStatus>(`${PUBLIC}/return/${enc(returnToken)}/status`, { auth: false, ...opts }),
  /** Simulator TEST page (404 outside simulator mode). */
  simSession: (c: OwletlyClient, token: string, opts?: Opts) => c.get<SimPage>(`${PUBLIC}/sim/${enc(token)}`, { auth: false, ...opts }),
  simComplete: (c: OwletlyClient, token: string, outcome: SimOutcome, opts?: Opts) =>
    c.post<SimPage>(`${PUBLIC}/sim/${enc(token)}/complete`, { outcome }, { auth: false, idempotencyKey: true, ...opts }),
} as const

/** Query keys for the payments module. */
export const paymentsKeys = {
  all: ['payments'] as const,
  providers: () => ['payments', 'providers'] as const,
  settings: () => ['payments', 'settings'] as const,
  attempts: (filter?: AttemptFilter) => ['payments', 'attempts', filter ?? {}] as const,
  attempt: (id: ID) => ['payments', 'attempt', id] as const,
  settlements: (params?: PageParams) => ['payments', 'settlements', params ?? {}] as const,
  settlement: (id: ID) => ['payments', 'settlement', id] as const,
  disputes: (status?: DisputeStatus) => ['payments', 'disputes', status ?? ''] as const,
  webhookEvents: (attemptId?: ID) => ['payments', 'webhook-events', attemptId ?? ''] as const,
  stats: (range?: { from?: string; to?: string }) => ['payments', 'stats', range ?? {}] as const,
  publicStatus: (token: string) => ['payments', 'public-status', token] as const,
  simSession: (token: string) => ['payments', 'sim', token] as const,
}

/** True when the attempt holds captured money (possibly partly refunded or disputed). */
export const isPaid = (s: PaymentStatus) => PAID_STATUSES.includes(s)
/** True while the payer can still act. */
export const isOpen = (s: PaymentStatus) => OPEN_STATUSES.includes(s)
