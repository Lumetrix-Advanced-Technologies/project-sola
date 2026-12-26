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
import type { ID, MoneyValue, Page, Timestamp } from '../types'
import type { CheckoutMethod, ConnectResult, LinkResult, NextAction, PaymentDispute, PaymentMethodInfo, PaymentMode, PaymentProvider, PaymentProviderName, PaymentRefund, PaymentStats, PaymentStatus, ProviderAccount, ProviderOverride, PublicPaymentStatus, Settlement, SettlementView, SimOutcome, SimPage, WebhookEvent } from '../generated/payments.generated'
export type * from '../generated/payments.generated'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent
const API = '/v1/payments'
const PUBLIC = '/public/v1/payments'
/**
 * Nagad (Bangladesh): a merchant's own Nagad account took shoppers' payments until the founders' decision of 2026-12-07
 * (Nagad collects Owletly's own invoices only now); the rows of those payments still name it, and their refunds are
 * manual (`refund_mode: 'manual'`). Part of `PaymentProviderName` since BUG-1541.
 */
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
/** The operator flag of the Bangladesh card contingency (default off). */
export const BD_CARD_CONTINGENCY_FLAG = 'payments.bd_card_contingency'
/** SSLCommerz page channels (`credentials.sslcommerz.channels`): auto = cards only while bKash or Nagad direct works. */
export type SSLCommerzChannels = 'auto' | 'cards' | 'all'
/**
 * How a provider's payments are refunded: `api` (Owletly sends it), or `manual` (Nagad has no refund API: the merchant
 * refunds in the provider's merchant panel, then confirms the pending manual refund in Owletly with its reference).
 */
export type RefundMode = 'api' | 'manual'
export type PaymentPurpose = 'order_prepayment' | 'advance_fee'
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
export type DisputeStatus = 'open' | 'won' | 'lost' | 'closed'
export type WebhookStatus = 'received' | 'processed' | 'ignored' | 'failed'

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

export interface AttemptDetail extends PaymentAttempt {
  /** `manual` for Nagad payments (from 2026-12-02). */
  refund_mode?: RefundMode
  refunds: PaymentRefund[]
  disputes: PaymentDispute[]
  webhooks: WebhookEvent[]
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
