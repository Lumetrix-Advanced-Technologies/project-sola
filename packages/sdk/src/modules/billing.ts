/**
 * billing — the workspace's Sola plan, subscription and invoices (ADR-0021 Flow A: the merchant pays Sola).
 * Server: services/core/internal/modules/billing · port: services/core/internal/contracts/billing.go ·
 * docs: kb/architecture/modules/billing.md.
 *
 * The rail follows the workspace's country pack: Bangladesh pays a BDT invoice by bKash (a pay link per cycle,
 * Sola-run reminders and suspension), every other country pays by card through Stripe Billing (Stripe-hosted
 * checkout and customer portal; card data never reaches Sola). One subscription view hides both.
 *
 * Access: reads need `billing.read` and the owner, admin or accountant role; every change (`checkout`,
 * `changePlan`, `cancel`, `resume`, `portal`, `payInvoice`) needs `billing.manage`, held by the OWNER only.
 *
 * Payments never complete in the console: a call that needs the payer returns `next_action` `{type:
 * 'redirect', url}` — send the browser there (bKash page, Stripe Checkout, or the simulator's TEST page in
 * development). The provider sends the payer back to Sola, which verifies the payment with the provider and
 * redirects to the console billing page with `?result=paid|active|pending|failed|cancelled|closed` (and
 * `invoice=<id>`). Refetch the subscription then; the query string is a hint, not proof.
 *
 * Suspended workspaces cannot call `/v1/billing` (the platform answers 403 `tenant_suspended`); every invoice
 * carries a public `pay_url` that keeps working while suspended — paying it reactivates the workspace.
 * Money is `{minor, currency}` (or `<name>_minor` + `currency`), never floats.
 */
import type { PageParams, RequestOptions, SolaClient } from '../client'
import type { Currency, ID, MoneyValue, Page, Timestamp } from '../types'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent
const API = '/v1/billing'

// ── enums ────────────────────────────────────────────────────────────────────────────────────

/** `grace`: the last reminder went out; suspension follows on `suspend_at`. */
export type SubscriptionStatus = 'trialing' | 'active' | 'past_due' | 'grace' | 'suspended' | 'cancelled'
/** `bkash` in Bangladesh, `stripe` elsewhere (country pack). */
export type BillingRail = 'bkash' | 'stripe'
/** `sola_managed`: Sola issues invoices + pay links and runs dunning. `provider_managed`: Stripe renews and retries. */
export type Collection = 'sola_managed' | 'provider_managed'
export type BillingInterval = 'month' | 'year'
export type InvoiceStatus = 'draft' | 'open' | 'paid' | 'void' | 'uncollectible'
/** `subscribe`: a plan purchase; `renewal`: the next period (dunning applies); `provider`: mirrored Stripe invoice. */
export type InvoiceKind = 'subscribe' | 'renewal' | 'provider'
export type BannerState =
  | 'none'
  | 'trial'
  | 'trial_ending'
  | 'invoice_due'
  | 'past_due'
  | 'grace'
  | 'suspended'
  | 'cancel_scheduled'
  | 'cancelled'
export type Severity = 'info' | 'warning' | 'critical'
/** `simulator` and `test` must show a clear TEST badge: no real money moves. */
export type ProviderMode = 'simulator' | 'test' | 'live'
/** `?result=` on the console billing page after a payment or checkout returns. */
export type ReturnResult = 'paid' | 'active' | 'pending' | 'failed' | 'mismatch' | 'ignored' | 'cancelled' | 'closed'
export type LimitKey = 'seats' | 'orders_per_month' | 'ai_conversations' | 'shield_checks'

/**
 * Problem `code`s the billing page should handle. 409 `subscription_unpaid` (pay the open invoice first),
 * `nothing_to_cancel`, `subscription_ended` (choose a plan again), `invoice_not_open`; 422 `plan_not_available`
 * (not sold in the workspace's currency), `portal_not_available` (bKash rail / no card subscription yet),
 * `recurring_not_supported`; 503 `billing_settings_invalid` (ops must fix the catalog), `module_killed`;
 * 403 `permission_denied` (not the owner), `tenant_suspended`.
 */
export type BillingProblemCode =
  | 'subscription_unpaid'
  | 'nothing_to_cancel'
  | 'subscription_ended'
  | 'invoice_not_open'
  | 'plan_not_available'
  | 'portal_not_available'
  | 'recurring_not_supported'
  | 'invoice_collected_by_provider'
  | 'billing_settings_invalid'
  | 'validation_failed'
  | 'permission_denied'
  | 'tenant_suspended'

// ── types ────────────────────────────────────────────────────────────────────────────────────

export interface NextAction {
  type: 'redirect' | 'none'
  url?: string
}

/** The legal entity that issues the tax invoice for the rail (shown on invoices only). */
export interface Issuer {
  name: string
  address?: string
  tax_id?: string
  timezone?: string
}

export interface Entitlements {
  plan: string
  status: SubscriptionStatus | 'none'
  modules: string[]
  /** A missing key means unlimited. */
  limits: Partial<Record<LimitKey | string, number>>
}

export interface Banner {
  state: BannerState
  severity?: Severity
  message?: string
  invoice_id?: ID
  /** Public pay link of the open invoice (works while suspended). */
  pay_url?: string
  due_at?: Timestamp
  suspend_at?: Timestamp
  trial_end?: Timestamp
}

export interface InvoiceLine {
  description: string
  quantity: number
  unit_amount_minor: number
  amount_minor: number
}

export interface Invoice {
  id: ID
  subscription_id: ID
  /** `SOLA-BD-2026-000001` / `SOLA-INT-2026-000001`: gapless per rail and year. */
  number: string
  rail: BillingRail
  kind: InvoiceKind
  plan_code: string
  period_start: Timestamp
  period_end: Timestamp
  lines: InvoiceLine[]
  amount_minor: number
  currency: Currency
  status: InvoiceStatus
  issued_at: Timestamp
  due_at: Timestamp
  paid_at?: Timestamp
  voided_at?: Timestamp
  void_reason?: string
  legal_issuer: Issuer
  provider: string
  provider_invoice_id?: string
  payment_attempt_id?: string
  payment_attempts: number
  /** Provider payment / charge id, or `manual:<reference>` for an ops reconciliation. */
  payment_ref?: string
  /** Stable public pay link (open Sola-collected invoices only). */
  pay_url?: string
  created_at: Timestamp
  updated_at: Timestamp
}

export interface Notification {
  id: ID
  kind: string
  severity: Severity
  title: string
  body: string
  invoice_id?: ID
  /** Owner user ids notified (there is no email yet: the console is the channel). */
  recipients: ID[]
  created_at: Timestamp
  dismissed_at?: Timestamp
}

export interface NextInvoice {
  date: Timestamp
  plan: string
  amount: MoneyValue
}

/** GET /v1/billing/subscription (starts the trial of a workspace that has no subscription yet). */
export interface Subscription {
  id: ID
  plan: string
  plan_name: string
  plan_name_bn?: string
  /** A change scheduled for the next cycle (Bangladesh rail). */
  pending_plan?: string
  status: SubscriptionStatus
  rail: BillingRail
  collection: Collection
  currency: Currency
  amount: MoneyValue
  interval: BillingInterval
  current_period_start: Timestamp
  current_period_end?: Timestamp
  trial_end?: Timestamp
  cancel_at_period_end: boolean
  past_due_since?: Timestamp
  suspend_at?: Timestamp
  legal_issuer: string
  issuer: Issuer
  next_invoice?: NextInvoice
  open_invoice?: Invoice
  banner: Banner
  entitlements: Entitlements
  /** Undismissed billing notices, newest first (max 5). */
  notifications: Notification[]
  portal_available: boolean
  provider_mode: ProviderMode
}

export interface Plan {
  code: string
  name: string
  name_bn?: string
  description?: string
  /** In the workspace's billing currency (BDT, USD, AUD). */
  amount: MoneyValue
  interval: BillingInterval
  trial_days: number
  /** Not a final price (international placeholders). */
  placeholder: boolean
  current: boolean
  pending: boolean
  entitlements: Entitlements
}

/** checkout / change-plan / cancel / resume. */
export interface CheckoutResult {
  subscription: Subscription
  invoice?: Invoice
  next_action: NextAction
  /** The change takes effect with the next billing cycle (no payment now). */
  scheduled: boolean
}

export interface PayResult {
  invoice: Invoice
  next_action: NextAction
}

export interface DunningEvent {
  id: ID
  subscription_id: ID
  invoice_id?: ID
  kind:
    | 'reminder'
    | 'past_due'
    | 'grace'
    | 'suspended'
    | 'suspension_skipped'
    | 'reactivated'
    | 'payment_failed'
    | 'trial_ending'
    | 'trial_ended'
  step: number
  details?: Record<string, unknown>
  occurred_at: Timestamp
}

// ── client ───────────────────────────────────────────────────────────────────────────────────

export const billing = {
  /** The subscription with banner, open invoice, entitlements and notices. Needs `billing.read`. */
  getSubscription: (c: SolaClient, opts?: Opts) => c.get<Subscription>(`${API}/subscription`, opts),
  /** The catalog priced in the workspace's billing currency. */
  listPlans: (c: SolaClient, opts?: Opts) => c.get<{ data: Plan[] }>(`${API}/plans`, opts).then((r) => r.data),
  /**
   * Buy a plan (owner). Bangladesh: a trialing / free workspace gets an invoice and a bKash `next_action`; a paying
   * one gets the change scheduled for the next cycle (`scheduled: true`). Elsewhere: a Stripe Checkout `next_action`.
   */
  checkout: (c: SolaClient, planCode: string, opts?: Opts) =>
    c.post<CheckoutResult>(`${API}/subscription/checkout`, { plan_code: planCode }, { idempotencyKey: true, ...opts }),
  /** Change plan (owner): same rules as `checkout`; choosing the current plan clears a scheduled change. */
  changePlan: (c: SolaClient, planCode: string, opts?: Opts) =>
    c.post<CheckoutResult>(`${API}/subscription/change-plan`, { plan_code: planCode }, { idempotencyKey: true, ...opts }),
  /** End the paid plan (or trial) at the period end; the workspace then moves to the free plan. */
  cancel: (c: SolaClient, opts?: Opts) => c.post<CheckoutResult>(`${API}/subscription/cancel`, undefined, { idempotencyKey: true, ...opts }),
  /** Undo a scheduled cancellation (card subscriptions: `next_action` opens the Stripe portal). */
  resume: (c: SolaClient, opts?: Opts) => c.post<CheckoutResult>(`${API}/subscription/resume`, undefined, { idempotencyKey: true, ...opts }),
  /** Stripe customer portal (card, invoices). 422 `portal_not_available` on the bKash rail. */
  portal: (c: SolaClient, opts?: Opts) =>
    c.post<{ next_action: NextAction }>(`${API}/portal`, undefined, { idempotencyKey: true, ...opts }).then((r) => r.next_action),
  /** Newest first. */
  listInvoices: (c: SolaClient, params?: PageParams, opts?: Opts) => c.page<Invoice>(`${API}/invoices`, params, opts),
  getInvoice: (c: SolaClient, id: ID, opts?: Opts) => c.get<Invoice>(`${API}/invoices/${enc(id)}`, opts),
  /** Open (or reuse) a payment for an open invoice (owner) and follow `next_action`. */
  payInvoice: (c: SolaClient, id: ID, opts?: Opts) =>
    c.post<PayResult>(`${API}/invoices/${enc(id)}/pay`, undefined, { idempotencyKey: true, ...opts }),
  /** Billing notices (undismissed unless `all`). */
  listNotifications: (c: SolaClient, all = false, opts?: Opts) =>
    c.get<{ data: Notification[] }>(`${API}/notifications`, { ...opts, query: all ? { all: true } : {} }).then((r) => r.data),
  dismissNotification: (c: SolaClient, id: ID, opts?: Opts) => c.post<void>(`${API}/notifications/${enc(id)}/dismiss`, undefined, opts),
  /** What dunning did (reminders, grace, suspension, reactivation), newest first. */
  listDunning: (c: SolaClient, opts?: Opts) => c.get<{ data: DunningEvent[] }>(`${API}/dunning`, opts).then((r) => r.data),
}

export type BillingApi = typeof billing

/** Page type for invoice lists, re-exported for convenience. */
export type InvoicePage = Page<Invoice>

/** True when the workspace must act (unpaid or suspended). */
export function needsPayment(s: Pick<Subscription, 'status'>): boolean {
  return s.status === 'past_due' || s.status === 'grace' || s.status === 'suspended'
}

/** Read the result the console billing page was redirected with (`?result=&invoice=`). */
export function returnResult(search: string): { result?: ReturnResult; invoiceId?: ID } {
  const q = new URLSearchParams(search)
  const result = (q.get('result') ?? undefined) as ReturnResult | undefined
  const invoiceId = q.get('invoice') ?? undefined
  return { result, invoiceId }
}

/** Query keys, so invalidation stays consistent across apps. */
export const billingKeys = {
  all: ['billing'] as const,
  subscription: () => ['billing', 'subscription'] as const,
  plans: () => ['billing', 'plans'] as const,
  invoices: (params?: PageParams) => ['billing', 'invoices', params ?? {}] as const,
  invoice: (id: ID) => ['billing', 'invoice', id] as const,
  notifications: (all = false) => ['billing', 'notifications', all] as const,
  dunning: () => ['billing', 'dunning'] as const,
}
