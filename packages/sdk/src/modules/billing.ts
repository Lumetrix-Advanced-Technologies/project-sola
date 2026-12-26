/**
 * billing — the workspace's Owletly plan, subscription and invoices (ADR-0021 Flow A: the merchant pays Owletly).
 * Server: services/core/internal/modules/billing · port: services/core/internal/contracts/billing.go ·
 * docs: kb/architecture/modules/billing.md.
 *
 * The rail follows the workspace's country pack: Bangladesh pays a BDT invoice by bKash (a pay link per cycle,
 * Owletly-run reminders and suspension), every other country pays by card through Stripe Billing (Stripe-hosted
 * checkout and customer portal; card data never reaches Owletly). One subscription view hides both.
 *
 * Access: reads need `billing.read` and the owner, admin or accountant role; every change (`checkout`,
 * `changePlan`, `cancel`, `resume`, `portal`, `payInvoice`) needs `billing.manage`, held by the OWNER only.
 *
 * Payments never complete in the console: a call that needs the payer returns `next_action` `{type:
 * 'redirect', url}` — send the browser there (bKash page, Stripe Checkout, or the simulator's TEST page in
 * development). The provider sends the payer back to Owletly, which verifies the payment with the provider and
 * redirects to the console billing page with `?result=paid|active|pending|failed|cancelled|closed` (and
 * `invoice=<id>`). Refetch the subscription then; the query string is a hint, not proof.
 *
 * Tax (0.2, country-locked): every new invoice carries VAT / GST of its RAIL's regime — BD VAT (Mushak-6.3 "Tax
 * Invoice") on the bKash rail, AU GST ("Tax invoice"; GST-free export abroad) on the Stripe rail; Lumetrix issues both
 * (ADR-0028) — with `net_minor + tax_minor = amount_minor` and a frozen `tax` snapshot (regime, code, rate, parties, title,
 * required fields, provenance, `verified_by_adviser`). Invoices issued before 0.2 are `tax_status: 'legacy'` (tax 0).
 * A Bangladeshi withholding entity pays `amount_due_minor` (total − VAT withheld at source) and records its
 * Mushak-6.6 certificate (`recordVDSCertificate`). The workspace's buyer details and declarations live in the tax
 * profile (`getTaxProfile` / `putTaxProfile`). Not tax advice: rates are unverified until an adviser signs off.
 *
 * Suspended workspaces cannot call `/v1/billing` (the platform answers 403 `tenant_suspended`); every invoice
 * carries a public `pay_url` that keeps working while suspended — paying it reactivates the workspace.
 * Money is `{minor, currency}` (or `<name>_minor` + `currency`), never floats.
 */
import type { PageParams, RequestOptions, OwletlyClient } from '../client'
import type { Currency, ID, MoneyValue, Page, Timestamp } from '../types'
import type { BillingInterval, BillingRefund, Catalog, CheckoutResult, DunningEvent, Entitlements, Invoice, ModuleChange, ModulesInput, ModulesResult, NextAction, Notification, PackCheckoutResult, PackRefundResult, PayProvider, PayResult, PlanCardPrice, PublicQuoteInput, Quote, Subscription, TaxProfile, TokenBalance, TokenBucket, TokenStatement, TokenUsage, TokensView, UsageItem } from '../generated/billing.generated'
export type * from '../generated/billing.generated'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent
const API = '/v1/billing'

// ── enums ────────────────────────────────────────────────────────────────────────────────────

/** `grace`: the last reminder went out; suspension follows on `suspend_at`. */
export type SubscriptionStatus = 'trialing' | 'active' | 'past_due' | 'grace' | 'suspended' | 'cancelled'
/** `owletly_managed`: Owletly issues invoices + pay links and runs dunning. `provider_managed`: Stripe renews and retries. */
export type Collection = 'owletly_managed' | 'provider_managed'
/** `subscribe`: a plan or module purchase; `renewal`: the next period (dunning applies); `provider`: mirrored Stripe invoice. */
export type InvoiceKind = 'subscribe' | 'renewal' | 'provider'
/**
 * `InvoiceKind` plus `upgrade` (from 2026-12-07): the prorated charge of modules added during a paid period. A separate
 * type so exhaustive `Record<InvoiceKind, …>` maps keep compiling; `Invoice.kind` may carry `upgrade` (look it up with a
 * fallback, or type new maps with `AnyInvoiceKind`).
 */
export type AnyInvoiceKind = InvoiceKind | 'upgrade' | 'tokens'
/** `?result=` on the console billing page after a payment or checkout returns. */
export type ReturnResult = 'paid' | 'active' | 'pending' | 'failed' | 'mismatch' | 'ignored' | 'cancelled' | 'closed'
/**
 * `ReturnResult` plus `unapplied` (2026-12-02): money captured on another attempt of an invoice that was already
 * paid or void — e.g. the payer started on Nagad, paid with bKash, then finished the Nagad page too. It is recorded
 * and the owner gets a `payment_unapplied` notice (Owletly support refunds or credits it). A separate type so
 * exhaustive `Record<ReturnResult, …>` maps keep compiling; handle it where you read `?result=`.
 */
export type BillingReturnResult = ReturnResult | 'unapplied'
/**
 * `BillingReturnResult` plus `duplicate` (from 2026-12-07, BUG-0571): the checkout completed a second subscription while
 * one was running; it was cancelled and its payment is being refunded to the card. A separate type for the same reason.
 */
export type CheckoutReturnResult = BillingReturnResult | 'duplicate'
/** `pos_outlets` (track B9): branches with a POS register; an ERP tier's included outlets plus the outlets bought. */
export type LimitKey = 'seats' | 'orders_per_month' | 'ai_conversations' | 'shield_checks' | 'locations' | 'pos_outlets'

/**
 * Settlement accounts that collect Owletly's own invoices (founders, 2026-12-02): Bangladeshi invoices are paid by
 * `bkash` or `nagad` (the payer's choice at pay time), other invoices by `stripe`. Every account belongs to the one
 * holder, Lumetrix (ADR-0028, D-1675).
 */
export type BillingProvider = 'bkash' | 'nagad' | 'stripe'
/** The legal entity holding every settlement account: Lumetrix (ADR-0028; a second holder existed before 2026-12-22). */
export type BillingHolder = 'lumetrix'

/** Request options of the calls that open a payment: `provider` is the payer's choice (Bangladesh: bkash | nagad). */
export type PayOpts = Opts & { provider?: BillingProvider }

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
  /** 422: the purchase's tax invoice needs buyer details (`missing`: legal_name, address, tax_id) — PUT the tax profile. */
  | 'tax_profile_required'
  /** 422: a consumer outside the issuer's country: held until Owletly support reviews the declarations. */
  | 'tax_review_required'
  /** 422: the workspace's country cannot be billed by that rail (country lock). */
  | 'billing_country_locked'
  /** 422: the invoice is above the configured bKash / Nagad payment cap (`meta.provider`). */
  | 'payment_amount_over_limit'
  /** 503: the chosen provider is switched off (`meta.provider`): offer the other one. */
  | 'provider_disabled'
  /** 503: the chosen provider's platform credentials are not configured yet (`meta.provider`). */
  | 'provider_not_ready'
  /** 503: no provider of the workspace's rail can collect right now. */
  | 'payment_provider_unavailable'
  /** 422: the invoice was not issued with VAT withheld at source. */
  | 'vds_not_applicable'
  /** 503: the tax engine is unavailable (no invoice is issued without it). */
  | 'tax_unavailable'
  /**
   * 503: a Bangladeshi workspace on the card rail asked for a card purchase or plan change while the card contingency
   * is closed (`meta.reason`: contingency_off | counsel_not_cleared). Its card subscription continues; cancel to return
   * to bKash / Nagad. From 2026-12-03.
   */
  | 'card_contingency_off'
export type VDSStatus = 'none' | 'pending' | 'received'

export interface TaxProfileView extends TaxProfile {
  country: string
  id_label: string
  /** The fields that matter in this workspace's market. */
  asks: string[]
  complete: boolean
  missing: string[]
  /** UI copy explaining why each is asked. */
  notes: string[]
}

export type TaxProfileInput = Partial<
  Pick<TaxProfile, 'legal_name' | 'address' | 'tax_id' | 'business_status' | 'withholding_entity' | 'australian_establishment'>
>

/** What a customer conversation is billed as (2026-12-12): rules and templates only, or an AI model replied. */
export type ConversationBilledType = 'auto_reply' | 'ai_chat'

/** The label sellers see for a conversation's billed type (billing history and the inbox). */
export const CONVERSATION_BILLED_LABEL: Record<ConversationBilledType, string> = {
  auto_reply: 'Auto-reply',
  ai_chat: 'AI chat',
}

/** The refund reason of an untouched pack refunded on request (D-1133). */
export type PackRefundReason = 'pack_unused'

/** The workspace's usage of its plan and module limits. */
export interface Usage {
  plan: string
  period_start: Timestamp
  period_end: Timestamp
  timezone: string
  warn_percent: number
  /** false: limits are counted and warned about, never refused yet (P2-14). */
  enforced: boolean
  items: UsageItem[]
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
  /** The amount includes VAT / GST (present from billing 0.2). */
  tax_inclusive?: boolean
  /** "includes VAT 15%", "plus GST 10%", "GST-free export" (absent when no tax applies). */
  tax_label?: string
  /** The price when paying by card under the Bangladesh card contingency (from 2026-12-03; see `CardContingency`). */
  card?: PlanCardPrice
}

// ── client ───────────────────────────────────────────────────────────────────────────────────

export const billing = {
  /** The subscription with banner, open invoice, entitlements and notices. Needs `billing.read`. */
  getSubscription: (c: OwletlyClient, opts?: Opts) => c.get<Subscription>(`${API}/subscription`, opts),
  /** The catalog priced in the workspace's billing currency. */
  listPlans: (c: OwletlyClient, opts?: Opts) => c.get<{ data: Plan[] }>(`${API}/plans`, opts).then((r) => r.data),
  /**
   * Buy a plan (owner). Bangladesh: a trialing / free workspace gets an invoice and a bKash `next_action`; a paying
   * one gets the change scheduled for the next cycle (`scheduled: true`). Elsewhere: a Stripe Checkout `next_action`.
   */
  checkout: (c: OwletlyClient, planCode: string, opts?: PayOpts) => {
    const { provider, ...o } = opts ?? {}
    return c.post<CheckoutResult>(`${API}/subscription/checkout`, withProvider({ plan_code: planCode }, provider), { idempotencyKey: true, ...o })
  },
  /** `checkout` that first saves the buyer details / declarations the purchase's tax invoice needs. */
  checkoutWithTaxProfile: (c: OwletlyClient, planCode: string, taxProfile: TaxProfileInput, opts?: PayOpts) => {
    const { provider, ...o } = opts ?? {}
    return c.post<CheckoutResult>(`${API}/subscription/checkout`, withProvider({ plan_code: planCode, tax_profile: taxProfile }, provider),
      { idempotencyKey: true, ...o })
  },
  /**
   * Bangladesh card contingency (owner): buy `planCode` by card (Visa / Mastercard) on Stripe's hosted page. Only while
   * `subscription.card_contingency.offered`; the subscription moves to the card rail once Stripe confirms (verified, never
   * from the redirect). 422 `tax_review_required` / `tax_profile_required`: the business details (BIN) come first.
   */
  checkoutByCard: (c: OwletlyClient, planCode: string, opts?: Opts) =>
    c.post<CheckoutResult>(`${API}/subscription/checkout`, { plan_code: planCode, provider: 'stripe' }, { idempotencyKey: true, ...opts }),
  /** Change plan (owner): same rules as `checkout`; choosing the current plan clears a scheduled change. */
  changePlan: (c: OwletlyClient, planCode: string, opts?: PayOpts) => {
    const { provider, ...o } = opts ?? {}
    return c.post<CheckoutResult>(`${API}/subscription/change-plan`, withProvider({ plan_code: planCode }, provider), { idempotencyKey: true, ...o })
  },
  /** End the paid plan (or trial) at the period end; the workspace then moves to the free plan. */
  cancel: (c: OwletlyClient, opts?: Opts) => c.post<CheckoutResult>(`${API}/subscription/cancel`, undefined, { idempotencyKey: true, ...opts }),
  /**
   * Undo a scheduled cancellation. Card subscriptions are resumed at Stripe in place since 2026-12-12 (`next_action`
   * `none`, BUG-0440); a `redirect` (the provider's portal) remains possible for a provider that cannot resume in place.
   */
  resume: (c: OwletlyClient, opts?: Opts) => c.post<CheckoutResult>(`${API}/subscription/resume`, undefined, { idempotencyKey: true, ...opts }),
  /** Stripe customer portal (card, invoices). 422 `portal_not_available` on the bKash rail. */
  portal: (c: OwletlyClient, opts?: Opts) =>
    c.post<{ next_action: NextAction }>(`${API}/portal`, undefined, { idempotencyKey: true, ...opts }).then((r) => r.next_action),
  /** Newest first. */
  listInvoices: (c: OwletlyClient, params?: PageParams, opts?: Opts) => c.page<Invoice>(`${API}/invoices`, params, opts),
  getInvoice: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Invoice>(`${API}/invoices/${enc(id)}`, opts),
  /**
   * Open (or reuse) a payment for an open invoice (owner) and follow `next_action`. `opts.provider` is the payer's
   * choice (Bangladesh: bkash | nagad; default: the invoice's last provider, else the rail's default); the open
   * attempt is reused only on the same provider. 503 `provider_disabled` / `provider_not_ready`: offer the other.
   */
  payInvoice: (c: OwletlyClient, id: ID, opts?: PayOpts) => {
    const { provider, ...o } = opts ?? {}
    return c.post<PayResult>(`${API}/invoices/${enc(id)}/pay`, provider ? { provider } : undefined, { idempotencyKey: true, ...o })
  },
  /** Billing notices (undismissed unless `all`). */
  listNotifications: (c: OwletlyClient, all = false, opts?: Opts) =>
    c.get<{ data: Notification[] }>(`${API}/notifications`, { ...opts, query: all ? { all: true } : {} }).then((r) => r.data),
  dismissNotification: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<void>(`${API}/notifications/${enc(id)}/dismiss`, undefined, opts),
  /** What dunning did (reminders, grace, suspension, reactivation), newest first. */
  listDunning: (c: OwletlyClient, opts?: Opts) => c.get<{ data: DunningEvent[] }>(`${API}/dunning`, opts).then((r) => r.data),
  /** Buyer details and declarations, with what this market asks for. Needs `billing.read`. */
  getTaxProfile: (c: OwletlyClient, opts?: Opts) => c.get<TaxProfileView>(`${API}/tax-profile`, opts),
  /** Update buyer details / declarations (owner). Applies to invoices issued afterwards. */
  putTaxProfile: (c: OwletlyClient, input: TaxProfileInput, opts?: Opts) =>
    c.put<TaxProfileView>(`${API}/tax-profile`, input, { idempotencyKey: true, ...opts }),
  /** The module catalogue in the workspace's currency with its current modules. Needs `billing.read`. From 2026-12-07. */
  getCatalog: (c: OwletlyClient, opts?: Opts) => c.get<Catalog>(`${API}/catalog`, opts),
  /**
   * Price a selection for this workspace (its tax) and preview what choosing it would do (purchase, prorated upgrade,
   * removals at the period end). Read only. From 2026-12-07.
   */
  quote: (c: OwletlyClient, input: Omit<ModulesInput, 'tax_profile'>, opts?: Opts) =>
    c.post<{ quote: Quote; preview: ModuleChange }>(`${API}/quote`, input, { idempotencyKey: false, ...opts }),
  /**
   * Choose the workspace's modules (owner). Not paying for modules yet: a purchase invoice (`next_action` to pay).
   * Paying: added modules start at once with a prorated charge (an `upgrade` invoice to pay, or immediately when nothing
   * is due); removed ones end with the period; free modules switch at once. A paid ladder plan moves at its renewal.
   * Card subscriptions change in place (Stripe charges the prorated difference; a declined card changes nothing).
   */
  setModules: (c: OwletlyClient, input: ModulesInput, opts?: Opts) =>
    c.post<ModulesResult>(`${API}/subscription/modules`, input, { idempotencyKey: true, ...opts }),
  /** Refunds Owletly owes this workspace (duplicate payments). Needs `billing.read`. */
  listRefunds: (c: OwletlyClient, opts?: Opts) => c.get<{ data: BillingRefund[] }>(`${API}/refunds`, opts).then((r) => r.data),
  /** Each limit's use this month (seats now), its limit and state: counted and warned about, never enforced yet (P2-14). Needs `billing.read`. */
  getUsage: (c: OwletlyClient, opts?: Opts) => c.get<Usage>(`${API}/usage`, opts),
  /** The action-token balance, buckets, tiers, the last 30 days and the packs on sale. Needs `billing.read`. From 2026-12-11. */
  getTokens: (c: OwletlyClient, opts?: Opts) => c.get<TokensView>(`${API}/tokens`, opts),
  /** Token use per action and day (default the last 30 days). Needs `billing.read`. */
  getTokenUsage: (c: OwletlyClient, span?: { from?: string; to?: string }, opts?: Opts) =>
    c.get<TokenUsage>(`${API}/tokens/usage`, { ...opts, query: { ...(span ?? {}) } }),
  /** The ledger rows (grants, use, expiry, refunds) with the balance. Needs `billing.read`. */
  getTokenStatement: (c: OwletlyClient, span?: { from?: string; to?: string; limit?: number }, opts?: Opts) =>
    c.get<TokenStatement>(`${API}/tokens/statement`, { ...opts, query: { ...(span ?? {}) } }),
  /**
   * Buy a token pack (owner): an invoice of kind `tokens` (tax-inclusive) and its `next_action`. Bangladesh pays by bKash
   * or Nagad (`opts.provider`), elsewhere by card. The tokens arrive when the payment is verified; a second call for the
   * same pack reuses the open invoice. 422 `tokens_not_metered` while the workspace's tokens are not in use yet, 422
   * `pricing_not_approved` with real money while the prices are a proposal (approved since 2026-12-11; after an unapproved
   * edit): show the packs as not on sale. Pilot workspaces pay list price (D-1136).
   */
  buyTokenPack: (c: OwletlyClient, packCode: string, opts?: PayOpts) => {
    const { provider, ...o } = opts ?? {}
    return c.post<PackCheckoutResult>(`${API}/tokens/packs/${enc(packCode)}/checkout`, provider ? { provider } : undefined,
      { idempotencyKey: true, ...o })
  },
  /**
   * Refund an untouched token pack (owner; D-1133, from 2026-12-11): within 3 business days of its purchase (the
   * workspace's country and time zone; Bangladesh Sunday to Thursday) and only while none of its tokens was used. Its
   * tokens leave the balance at once; the money goes back to the wallet or card that paid. Offer it on buckets with
   * `refundable_until`. 422 `pack_used`, `refund_window_passed` {deadline, business_days (the catalogue's window it
   * applied, since 2026-12-19)}: word the window from it or `TokensView.pack_refund_business_days`, never a fixed
   * number (BUG-1055); 409 `pack_refund_requested`.
   */
  requestPackRefund: (c: OwletlyClient, bucketId: ID, reason?: string, opts?: Opts) =>
    c.post<PackRefundResult>(`${API}/tokens/buckets/${enc(bucketId)}/refund`, reason ? { reason } : undefined, { idempotencyKey: true, ...opts }),
  /** The public catalogue for the site's pricing page (no credentials). */
  publicCatalog: (c: OwletlyClient, market?: { country?: string; currency?: Currency }, opts?: Opts) =>
    c.get<Catalog>('/public/v1/billing/catalog', { ...opts, auth: false, query: { ...(market ?? {}) } }),
  /** The public quote for the pricing page's configurator (no credentials; tax for a business customer by default). */
  publicQuote: (c: OwletlyClient, input: PublicQuoteInput, opts?: Opts) =>
    c.post<Quote>('/public/v1/billing/quote', input, { ...opts, auth: false, idempotencyKey: false }),
  /** Record the Mushak-6.6 certificate of an invoice paid net of VAT withheld at source (owner). */
  recordVDSCertificate: (c: OwletlyClient, invoiceId: ID, certificateNumber: string, certificateDate: string, opts?: Opts) =>
    c.post<Invoice>(`${API}/invoices/${enc(invoiceId)}/vds-certificate`, { certificate_number: certificateNumber, certificate_date: certificateDate },
      { idempotencyKey: true, ...opts }),
}

export type BillingApi = typeof billing

function withProvider<T extends object>(body: T, provider?: BillingProvider): T & { provider?: BillingProvider } {
  return provider ? { ...body, provider } : body
}

/** The pay buttons to show: the usable providers, default first. */
export function usablePayProviders(s: Pick<Subscription, 'pay_providers'>): PayProvider[] {
  return (s.pay_providers ?? []).filter((p) => p.usable).sort((a, b) => Number(b.default) - Number(a.default))
}

/** True when the Bangladesh card contingency lets this workspace buy a plan by card now. */
export function cardOffered(s: Pick<Subscription, 'card_contingency'>): boolean {
  return Boolean(s.card_contingency?.offered && s.card_contingency.ready)
}

/**
 * The provider's confirmation page when an open invoice's card payment waits for the owner (3-D Secure), else
 * undefined. Send the owner there ("Confirm payment"), not to the card portal: the card works. From 2026-12-03.
 */
export function confirmationLink(inv: Pick<Invoice, 'status' | 'action_required' | 'action_url'>): string | undefined {
  return inv.status === 'open' && inv.action_required && inv.action_url ? inv.action_url : undefined
}

/** The flag ops switches for the subscription side of the Bangladesh card contingency. */
export const BILLING_CARD_CONTINGENCY_FLAG = 'billing.bd_card_contingency'

/** Page type for invoice lists, re-exported for convenience. */
export type InvoicePage = Page<Invoice>

/** True when the workspace is on the per-module plan. */
export function isModular(s: Pick<Subscription, 'plan'>): boolean {
  return s.plan === 'modules'
}

/** The module codes the workspace has now (active and ending at the period end). */
export function currentModules(s: Pick<Subscription, 'items'>): string[] {
  return (s.items ?? []).filter((i) => i.status === 'active' || i.status === 'removing').map((i) => i.code)
}

/** The product tier an item or invoice-line code carries (`tier_keeper` → `keeper`), or undefined for a v1 module. */
export function tierOfItem(code: string): string | undefined {
  return code.startsWith('tier_') ? code.slice('tier_'.length) : undefined
}

/** The product tiers the workspace bought and holds now (active and ending at the period end), add-ons included. */
export function currentTiers(s: Pick<Subscription, 'items'>): string[] {
  return currentModules(s).map(tierOfItem).filter((t): t is string => t !== undefined)
}

/** True while an untouched pack may still be refunded on request (D-1133). */
export function packRefundable(b: Pick<TokenBucket, 'source' | 'state' | 'refundable_until'>, now: Date = new Date()): boolean {
  return b.source === 'pack' && b.state === 'open' && !!b.refundable_until && new Date(b.refundable_until).getTime() > now.getTime()
}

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
  taxProfile: () => ['billing', 'tax-profile'] as const,
  catalog: () => ['billing', 'catalog'] as const,
  quote: (input: unknown) => ['billing', 'quote', input] as const,
  refunds: () => ['billing', 'refunds'] as const,
  usage: () => ['billing', 'usage'] as const,
  tokens: () => ['billing', 'tokens'] as const,
  tokenUsage: (span?: unknown) => ['billing', 'tokens', 'usage', span ?? {}] as const,
  tokenStatement: (span?: unknown) => ['billing', 'tokens', 'statement', span ?? {}] as const,
}

/** AI chats a balance pays for (15 tokens each by default). */
export function aiChatsFor(tokens: number, perChat = 15): number {
  return perChat > 0 ? Math.floor(Math.max(tokens, 0) / perChat) : 0
}

/**
 * The label of a customer conversation's billed type (billing history and the inbox): "Auto-reply" or "AI chat"; `undefined`
 * for anything else (2026-12-12).
 */
export function conversationLabel(billed?: string | null): string | undefined {
  return billed === 'auto_reply' || billed === 'ai_chat' ? CONVERSATION_BILLED_LABEL[billed] : undefined
}

/** The balance state to show: `empty`, `low` or `ok`. */
export function tokenState(b: Pick<TokenBalance, 'low' | 'empty'>): 'empty' | 'low' | 'ok' {
  return b.empty ? 'empty' : b.low ? 'low' : 'ok'
}
