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

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent
const API = '/v1/billing'

// ── enums ────────────────────────────────────────────────────────────────────────────────────

/** `grace`: the last reminder went out; suspension follows on `suspend_at`. */
export type SubscriptionStatus = 'trialing' | 'active' | 'past_due' | 'grace' | 'suspended' | 'cancelled'
/** `bkash` in Bangladesh, `stripe` elsewhere (country pack). */
export type BillingRail = 'bkash' | 'stripe'
/** `owletly_managed`: Owletly issues invoices + pay links and runs dunning. `provider_managed`: Stripe renews and retries. */
export type Collection = 'owletly_managed' | 'provider_managed'
export type BillingInterval = 'month' | 'year'
export type InvoiceStatus = 'draft' | 'open' | 'paid' | 'void' | 'uncollectible'
/** `subscribe`: a plan or module purchase; `renewal`: the next period (dunning applies); `provider`: mirrored Stripe invoice. */
export type InvoiceKind = 'subscribe' | 'renewal' | 'provider'
/**
 * `InvoiceKind` plus `upgrade` (from 2026-12-07): the prorated charge of modules added during a paid period. A separate
 * type so exhaustive `Record<InvoiceKind, …>` maps keep compiling; `Invoice.kind` may carry `upgrade` (look it up with a
 * fallback, or type new maps with `AnyInvoiceKind`).
 */
export type AnyInvoiceKind = InvoiceKind | 'upgrade' | 'tokens'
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

/** One way to pay the workspace's invoices (`Subscription.pay_providers`): show a pay button per `usable` one. */
export interface PayProvider {
  name: BillingProvider
  label: string
  label_bn: string
  /** "Nagad merchant account" */
  account_label: string
  /**
   * @deprecated 2026-12-08: no longer sent (the internal holder entity is never shown to merchants, B-01). Use
   * `holder_entity`. Kept optional so older payloads still type-check.
   */
  holder?: BillingHolder
  /** The public issuer, "Lumetrix · Owletly team" (founders, 2026-12-07). */
  holder_entity: string
  default: boolean
  /** Kill flag `billing.provider.<name>.enabled` (per workspace or global). */
  enabled: boolean
  /** Platform credentials complete, or simulator mode. */
  ready: boolean
  /** enabled && ready: offer it. */
  usable: boolean
  mode: ProviderMode
  reason?: 'killed' | 'credentials_missing'
}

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

// ── types ────────────────────────────────────────────────────────────────────────────────────

export interface NextAction {
  type: 'redirect' | 'none'
  url?: string
}

/** The legal entity that issues the tax invoice for the rail (shown on invoices only) and holds its account. */
export interface Issuer {
  name: string
  address?: string
  /** Deprecated: `registration_id`. */
  tax_id?: string
  /** ISO country: selects the tax regime of the rail's invoices (BD for bKash). */
  country?: string
  /** BIN (Bangladesh) / ABN (Australia). */
  registration_id?: string
  tax_registered?: boolean
  account_label?: string
  timezone?: string
  fiscal_year_start_month?: number
}

/** `legacy`: issued before 0.2 (tax 0); `computed`: Owletly computed it; `provider`: mirrored from Stripe Billing. */
export type TaxStatus = 'legacy' | 'computed' | 'not_registered' | 'unconfigured' | 'provider'
export type VDSStatus = 'none' | 'pending' | 'received'
export type BusinessStatus = 'unknown' | 'business' | 'consumer'

export interface TaxParty {
  /** The party as printed: the public issuer line ("Lumetrix · Owletly team") for the seller, the legal name for the buyer. */
  name: string
  /** The seller's registered company name (billing setting `issuer.legal_name`, ADR-0028); absent on the buyer and on older invoices. */
  legal_name?: string
  address?: string
  country?: string
  /** The registration under the REGIME's label (BIN on the Bangladesh rail, ABN on the international rail, else Tax ID): the one id the regime's tax invoice requires. */
  id_label?: string
  id?: string
  /** The seller's Australian Business Number (setting `issuer.abn`, ADR-0028), an additional seller field on both rails once set; on the international rail it is also `id`. Absent on the buyer and the agent. */
  abn?: string
  /** The seller's billing contact (setting `issuer.email`), when recorded. */
  email?: string
}

/** The frozen tax snapshot of an invoice (what the tax invoice prints). */
export interface InvoiceTax {
  status: TaxStatus
  regime: string
  regime_version?: string
  regime_status?: string
  country: string
  tax_name?: string
  /** "Tax Invoice" (BD, Mushak-6.3), "Tax invoice" (AU) or "Invoice". */
  title: string
  title_local?: string
  form?: string
  tax_invoice: boolean
  code?: string
  code_name?: string
  rate_bps: number
  treatment?: string
  /** Catalog prices include the tax (carved out) vs exclude it (added). */
  inclusive: boolean
  rounding?: string
  rule?: 'domestic' | 'foreign' | 'foreign_fallback'
  rule_reason?: string
  decision_required: boolean
  issuer: TaxParty
  /**
   * ADR-0028: the Bangladesh collection agent's legal line ("Collected on behalf of the seller by <name>, BIN <bin>"), on
   * Bangladesh invoices only and only once the operators record one; never a party to revenue.
   */
  collection_agent?: TaxParty
  buyer: TaxParty & { business_status: BusinessStatus; withholding_entity?: boolean; australian_establishment?: boolean; operator_reviewed?: boolean }
  buyer_details_required: boolean
  buyer_details_missing?: string[]
  required_fields?: string[]
  footer?: string
  source_url?: string
  source_ref?: string
  verified_at?: string
  confidence?: string
  /** False until a tax adviser confirmed the rate and the rule: show "not verified by an adviser". */
  verified_by_adviser: boolean
  withholding_at_source?: boolean
  provider_tax_rate_ids?: string[]
  warnings?: string[]
}

/** A refund recorded against a paid invoice (BD: Mushak-6.7 credit note). */
export interface CreditNote {
  id: ID
  invoice_id: ID
  number: string
  rail: BillingRail
  /** The settlement account the refund leaves (the one that collected the invoice). From 2026-12-02. */
  account?: BillingProvider
  currency: Currency
  amount_minor: number
  net_minor: number
  tax_minor: number
  reason: string
  reference: string
  refunded_at: Timestamp
  tax: {
    form?: string
    regime?: string
    code?: string
    rate_bps: number
    original_number: string
    original_issued_at: string
    tax_effect_minor: number
    nature: string
    recipient_needed: boolean
    recipient: TaxParty
    /** The credit note's seller line, the same as a new invoice's (Lumetrix on every rail, ADR-0028); absent on credit notes recorded before 2026-12-22. */
    issuer?: TaxParty
    /** The Bangladesh collection agent's legal line: Bangladesh-rail credit notes only, and only when setting `bd_collection_agent` is recorded. */
    collection_agent?: TaxParty
    off_platform: boolean
    warnings?: string[]
  }
  created_at: Timestamp
}

/** The workspace's buyer details and declarations (tax evidence on every invoice). */
export interface TaxProfile {
  legal_name: string
  address: string
  /** BIN (Bangladesh), ABN (Australia), tax id elsewhere. */
  tax_id: string
  business_status: BusinessStatus
  /** Bangladesh: deducts VAT at source (any limited company, or turnover ≥ Tk 10 crore). */
  withholding_entity: boolean
  /** Outside Australia: the subscription is provided to / used by an entity in Australia. */
  australian_establishment: boolean
  declared_at?: Timestamp
  operator_reviewed_at?: Timestamp
  operator_note?: string
  updated_at?: Timestamp
}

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

/** How the Bangladesh rail collects: every payment is authorised by the customer (no automatic debit). */
export interface CollectionNotice {
  /** A Owletly pay link per invoice on the Bangladesh rail (bKash or Nagad, the payer's choice). */
  method: 'bkash_pay_link'
  /** The wallets the payer can choose now (usable providers, default first). From 2026-12-02. */
  providers?: BillingProvider[]
  automatic: false
  text: string
  text_bn: string
  cancel: string
  /** Shown when the workspace declared VAT withholding at source. */
  vds?: string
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
  /**
   * Public pay link of the open invoice (works while suspended). While the provider waits for the owner's 3-D Secure
   * confirmation it is that confirmation page (= `action_url`).
   */
  pay_url?: string
  /**
   * The open invoice's card payment waits for the owner's confirmation (3-D Secure) on the provider's hosted page
   * (Stripe's hosted invoice page); the message says so. From 2026-12-03 (BUG-0567).
   */
  action_url?: string
  due_at?: Timestamp
  suspend_at?: Timestamp
  trial_end?: Timestamp
}

export interface InvoiceLine {
  /** The module or product tier billed (`tier_keeper`, `tier_extra_seat`: tiers carry the `tier_` prefix; from 2026-12-11). */
  code?: string
  list_amount_minor?: number
  description: string
  quantity: number
  /** An add-on bought in a number (extra seats, POS outlets). */
  units?: number
  /** Action tokens a token-pack line buys. */
  tokens?: number
  /** The catalog price as declared (tax-inclusive when `tax.inclusive`). */
  unit_amount_minor: number
  amount_minor: number
  tax_code?: string
  tax_rate_bps?: number
  net_minor?: number
  tax_minor?: number
  gross_minor?: number
}

export interface Invoice {
  id: ID
  subscription_id: ID
  /** `OWL-BD-2026-000001` / `OWL-INT-2026-000001`: gapless per rail and year. */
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
  /** The provider of the invoice's latest attempt or payment (see `account`). */
  provider: string
  /**
   * The settlement account: the provider that collected it (else the one last offered, else the rail's default).
   * From 2026-12-02.
   */
  account?: BillingProvider
  provider_invoice_id?: string
  payment_attempt_id?: string
  payment_attempts: number
  /** Provider payment / charge id, or `manual:<reference>` for an ops reconciliation. */
  payment_ref?: string
  /** Stable public pay link (open Owletly-collected invoices only): the invoice's last provider, else the default. */
  pay_url?: string
  /** Bangladesh: one pay link per wallet (`pay_url?provider=…`), the payer's choice. From 2026-12-02. */
  pay_urls?: Partial<Record<'bkash' | 'nagad', string>>
  // Tax (billing 0.2). Always present in responses from 0.2 servers; optional so older fixtures still type-check.
  /** net + tax = amount (legacy invoices: net = amount, tax 0). */
  net_minor?: number
  tax_minor?: number
  tax_status?: TaxStatus
  tax?: InvoiceTax
  /** VAT withheld at source by the customer (BD VDS): settled by its Mushak-6.6 certificate, never dunned. */
  vds_withheld_minor?: number
  vds_status?: VDSStatus
  vds_certificate?: string
  vds_certificate_date?: Timestamp
  /** What the customer pays through the rail (amount − VAT withheld). */
  amount_due_minor?: number
  refunded_minor?: number
  /** Detail reads only. */
  credit_notes?: CreditNote[]
  /**
   * A provider-collected renewal waits for the owner to confirm the card payment (3-D Secure: the card works, the bank
   * asks for a check) on `action_url`, the provider's hosted invoice page; `billing.payInvoice` redirects there too.
   * Open invoices only. From 2026-12-03 (BUG-0567).
   */
  action_required?: boolean
  action_required_at?: Timestamp
  action_url?: string
  /**
   * Bangladesh invoices: the signed public download link of the Mushak-6.3 PDF (English labels) and one link per label
   * language (`bn`, `en`). Rendered by a job when the invoice is issued, or on the first download; the links work for as
   * long as the invoice is kept. Absent on international and provider (Stripe) invoices. From 2026-12-23 (E13).
   */
  document_url?: string
  document_urls?: Partial<Record<'bn' | 'en', string>>
  created_at: Timestamp
  updated_at: Timestamp
}

export interface Notification {
  id: ID
  /** e.g. `payment_failed`, `payment_action_required` (from 2026-12-03: the body carries the confirmation link), `dunning_reminder`. */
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
  /**
   * A card plan is bought and the provider (Stripe Billing) renews it. During a trial the status stays `trialing` and
   * the card is charged when the trial ends, so do not ask for a plan (BUG-0462, from 2026-12-12; absent from older
   * servers).
   */
  has_provider_subscription?: boolean
  provider_mode: ProviderMode
  /** Bangladesh rail: show next to the plan purchase and on invoices. */
  collection_notice?: CollectionNotice
  /** The ways to pay this workspace's invoices with their readiness (Bangladesh: bKash and Nagad). From 2026-12-02. */
  pay_providers?: PayProvider[]
  /** Tax details the workspace should add (Billing → Tax details). Present from billing 0.2. */
  tax_profile_missing?: string[]
  /**
   * Paying Owletly by card under the Bangladesh card contingency (D-586, from 2026-12-03): present only for a Bangladeshi
   * workspace while the card is offered, or while its subscription is on the card rail. Absent otherwise — Bangladeshi
   * workspaces never see the card while the contingency is off.
   */
  card_contingency?: CardContingency
  /** The workspace's modules on the per-module plan (`plan: 'modules'`), from 2026-12-07. */
  items?: SubscriptionItem[]
  /** Free modules the owner switched off (owlEDU). */
  switched_off?: string[]
  /** The real-merchant pilot terms when enrolled (Q-7). */
  pilot?: { until: Timestamp; charging: boolean; discount_bps: number }
}

// ── per-module billing (from 2026-12-07: B-10, NEW-7, P2-05, P2-09, P2-14) ──────────────────────────────────────────

/** `core`: every workspace has it (the Owletly base); `paid`: billed per module; `free`: free and optional (owlEDU). */
export type ModuleKind = 'core' | 'paid' | 'free'
/** `active`: entitled and billed; `removing`: ends at `remove_at` (a downgrade at the period end); `scheduled`: starts next period. */
export type ItemStatus = 'active' | 'removing' | 'scheduled'

export interface SubscriptionItem {
  code: string
  status: ItemStatus
  /** Catalogue list price per interval when added. */
  unit_amount_minor: number
  currency: Currency
  source: 'checkout' | 'upgrade' | 'migration' | 'operator' | 'provider'
  added_at: Timestamp
  remove_at?: Timestamp
  /** An add-on bought in a number (extra seats, POS outlets); absent = 1. From 2026-12-11. */
  quantity?: number
}

export interface CatalogModule {
  code: string
  name: string
  name_bn?: string
  description?: string
  description_bn?: string
  /** Owletly, owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR. */
  suite: string
  kind: ModuleKind
  /** `coming_soon`: listed with its price, not sold yet (every future suite is a module, NEW-7). */
  availability: 'available' | 'coming_soon'
  /** Codes added with this one (owlKEEPER inbox requires checkout). */
  requires: string[]
  /** Platform module ids it switches on. */
  modules: string[]
  /** Tax-inclusive list prices in the catalogue's currency (minor units). */
  monthly_minor: number
  yearly_minor: number
  limits?: Partial<Record<LimitKey, number>>
  /** Tenant view: the workspace has it; `status` its item status. */
  current?: boolean
  status?: ItemStatus
}

export interface CatalogBundle {
  code: string
  name: string
  name_bn?: string
  description?: string
  modules: string[]
  monthly_minor: number
  /** The members' monthly sum and the saving. */
  list_minor: number
  saving_minor: number
}

/** GET /v1/billing/catalog (the workspace's currency and selection) and GET /public/v1/billing/catalog (pricing page). */
export interface Catalog {
  currency: Currency
  country: string
  /**
   * The v1 module prices' status. `proposal`: never approved by the founders — the legacy per-module catalogue, superseded
   * by plans and tokens (`pricing_status`, v2.2); show its prices as subject to change (N-06).
   */
  status: 'proposal' | 'approved'
  /** Says what this catalogue is (by default: the legacy v1 catalogue, superseded by v2.2). */
  note?: string
  /** A yearly selection costs this many months. */
  annual_months: number
  tax_inclusive: boolean
  /** e.g. "includes VAT 5%", "includes GST 10%", "GST-free export". */
  tax_label?: string
  issuer: string
  modules: CatalogModule[]
  bundles: CatalogBundle[]
  switched_off?: string[]
  pilot?: boolean
  /** v2 (ADR-0027): action tokens. `approved` since the founders' answer of 2026-12-11 (D-1130); `proposal` after an unapproved edit. */
  pricing_status?: 'proposal' | 'approved'
  token?: TokenUnit
  /** Metered actions priced for the view's country (tokens) and currency (`price_minor` at the smallest pack). */
  actions?: TokenAction[]
  /** Products with their tiers: Free start, Pay as you go, plans, add-ons. */
  products?: Product[]
  packs?: TokenPack[]
  tier_bundles?: TierBundle[]
  never_metered?: string[]
  /** Tenant view: the tiers the workspace holds. */
  current_tiers?: string[]
}

// ── action tokens (ADR-0027, from 2026-12-11) ─────────────────────────────────────────────────
//
// One prepaid balance of ACTION TOKENS per workspace pays for Owletly's metered actions (a customer conversation: an AI chat
// 15 or an auto-reply 3; a confirmation call 30, an SMS 8, a WhatsApp update 6 …). A customer conversation (one customer,
// up to 24 hours or 20 replies) is an auto-reply when only rules and templates answered it and an AI chat as soon as an AI
// model wrote a reply; it is charged at the highest type used in it, never both (founders, 2026-12-12). Never quote a
// per-reply price. Tokens are a prepayment for Owletly's own services only: not money, not transferable,
// no cash value. Plans add monthly tokens (unused ones roll over ONCE, up to one month's allowance, and are spent first;
// D-1131), packs add bought tokens (365 days; an untouched pack is refundable within 3 business days, D-1133), the Free
// start adds a one-time grant per product (90 days). Spending order: free start → grants → plan → packs, soonest expiry
// first. Order taking, checkout, stock sync and the basic fraud check never use tokens.

/** `off`: nothing metered; `shadow`: metered and shown, never refused; `enforce`: paid extras stop at zero. */
export type TokenMode = 'off' | 'shadow' | 'enforce'
export type TierKind = 'free' | 'payg' | 'plan' | 'add_on'
export type BucketSource = 'free_start' | 'grant' | 'plan' | 'pack'

export interface TokenUnit {
  name: string
  name_bn?: string
  what?: string
  /** The smallest pack's price per 1,000 tokens in the view's currency ("10 tokens = Tk 1"). */
  list_price_per_1000_minor: number
  annual_months: number
  /** Unused plan tokens carry over once, at most `cap_months` of the plan's allowance (D-1131; the pricing page states it, N-11). */
  plan_rollover?: { enabled: boolean; cap_months: number }
  /** An untouched pack is refundable on request within this many business days of its purchase (D-1133; 0 = never). */
  pack_refund_business_days?: number
}

export interface TokenAction {
  code: string
  name: string
  tokens: number
  unit?: string
  definition?: string
  /** Held before it runs (calls, broadcasts, live sessions), settled at the end. */
  reserve: boolean
  availability: 'available' | 'coming_soon'
  /** What happens at zero in enforce mode. */
  at_zero?: string
  /** A feature that makes it free (e.g. `full_shield`, `live_unlimited`). */
  included_with?: string
  extra_tokens?: number
  extra_unit?: string
  /** The list price at the smallest pack in whole minor units, rounded half to even (US$0.018 shows as 2 cents; N-10). */
  price_minor: number
  /** The exact list price of 1,000 such actions at the smallest pack (1800 = US$0.018 each); absent from older servers. */
  price_per_1000_minor?: number
  /**
   * The cheaper action this one replaces for the same customer conversation (`ai_chat` supersedes `auto_reply`): a
   * conversation is charged at the highest type used in it, never both (2026-12-12).
   */
  supersedes?: string
}

/** What a customer conversation is billed as (2026-12-12): rules and templates only, or an AI model replied. */
export type ConversationBilledType = 'auto_reply' | 'ai_chat'

/** The label sellers see for a conversation's billed type (billing history and the inbox). */
export const CONVERSATION_BILLED_LABEL: Record<ConversationBilledType, string> = {
  auto_reply: 'Auto-reply',
  ai_chat: 'AI chat',
}

export interface Tier {
  code: string
  kind: TierKind
  name: string
  recommended?: boolean
  monthly_minor: number
  yearly_minor: number
  tokens_per_period: number
  free_start_tokens?: number
  equivalent?: string
  seats: number | null
  /** Catalogue modules it switches on. */
  entitlements: string[]
  features: string[]
  limits?: Record<string, number>
  per?: string
  requires_tier?: string[]
  /** Tenant view: the workspace holds it. */
  current?: boolean
}

export interface Product {
  code: string
  name: string
  suite?: string
  summary?: string
  availability: 'available' | 'coming_soon'
  requires_product?: string
  tiers: Tier[]
}

export interface TokenPack {
  code: string
  tokens: number
  price_minor: number
  per_1000_minor: number
  expiry_days: number
}

export interface TierBundle {
  code: string
  name: string
  description?: string
  tiers: string[]
  monthly_minor: number
  list_minor: number
  saving_minor: number
}

export interface TokenBalance {
  mode: TokenMode
  /** left − held − debt (never below zero). */
  available: number
  left: number
  held: number
  debt: number
  /** This period's plan tokens plus valid packs (the base of the low threshold). */
  allowance: number
  low_at: number
  low: boolean
  empty: boolean
}

export interface TokenBucket {
  id: ID
  source: BucketSource
  product?: string
  tier?: string
  pack?: string
  period_start?: Timestamp
  period_end?: Timestamp
  tokens_granted: number
  tokens_left: number
  /** Net of tax; zero for free start, grants and plan tokens (rolled-over tokens of a paid period carry its token share). */
  value_minor: number
  value_left_minor: number
  currency?: Currency
  expires_at: Timestamp
  invoice_id?: ID
  grant_kind?: 'goodwill' | 'compensation' | 'alpha' | 'pilot' | 'correction'
  reason?: string
  state: 'open' | 'expired' | 'refunded'
  created_at: Timestamp
  /** Plan tokens carried over from the last period (D-1131): spent first, never carried again. */
  rollover?: boolean
  /** An untouched pack the owner may still have refunded (`requestPackRefund`) until then (D-1133). */
  refundable_until?: Timestamp
}

export interface TierHeld {
  product: string
  product_name: string
  tier: string
  tier_name: string
  kind: TierKind
  quantity: number
  source: 'default' | 'migration' | 'operator' | 'purchase' | 'pilot' | 'alpha'
  started_at: Timestamp
  period_start?: Timestamp
  period_end?: Timestamp
  tokens_per_period: number
}

export interface ActionUsage {
  action: string
  name?: string
  /**
   * Distinct actions metered. A customer conversation counts once, under what it is billed as (an auto-reply upgraded to
   * an AI chat is an AI chat, all its tokens included).
   */
  count: number
  tokens: number
  /** Shadow mode: actions enforce would have refused. */
  would_refuse: number
}

/** GET /v1/billing/tokens. */
export interface TokensView {
  mode: TokenMode
  balance: TokenBalance
  currency: Currency
  catalog_status: 'proposal' | 'approved'
  tiers: TierHeld[]
  buckets: TokenBucket[]
  last_30_days: ActionUsage[]
  packs: TokenPack[]
  consumption_order: BucketSource[]
  pack_expiry_days: number
  free_start_expiry_days: number
  /** Unused plan tokens carry over once, at most `cap_months` of the plan's allowance (D-1131). */
  plan_rollover?: { enabled: boolean; cap_months: number }
  /** An untouched pack is refundable on request within this many business days of its purchase (D-1133; 0 = never). */
  pack_refund_business_days?: number
  notes: string[]
}

/** GET /v1/billing/tokens/usage (days in the workspace's time zone). */
export interface TokenUsage {
  from: Timestamp
  to: Timestamp
  timezone: string
  days: (ActionUsage & { date: string })[]
  totals: ActionUsage[]
}

export interface TokenLedgerRow {
  id: ID
  at: Timestamp
  kind: 'grant' | 'consume' | 'reserve' | 'settle' | 'release' | 'expire' | 'adjust' | 'refund' | 'debt' | 'would_refuse'
  action?: string
  action_id?: string
  bucket_id?: ID
  tokens: number
  value_minor: number
  currency?: Currency
  source?: BucketSource
  mode?: TokenMode
  /**
   * Who: a member of the workspace, `"Owletly team"` for an operator's grant, correction or refund (never the operator's
   * name: 2026-12-11), or `"system"`.
   */
  actor: string
  /**
   * For an Owletly team grant or correction a neutral reason ("granted by the Owletly team"); `upgrade from auto_reply` on
   * the row that charged an upgrade's difference; `hold` on a hold's shadow refusal.
   */
  reason?: string
  /**
   * On a customer conversation's rows (`auto_reply`, `ai_chat`; 2026-12-12): what the conversation is billed as, the highest
   * type charged for its action id. Label it with CONVERSATION_BILLED_LABEL.
   */
  billed?: ConversationBilledType
  /** The row charged only the difference of an auto-reply conversation upgraded to an AI chat (3 + 12 = 15, never 18). */
  upgrade?: boolean
}

/** GET /v1/billing/tokens/statement. */
export interface TokenStatement {
  from: Timestamp
  to: Timestamp
  balance: TokenBalance
  rows: TokenLedgerRow[]
}

/** POST /v1/billing/tokens/packs/{code}/checkout: an invoice of kind `tokens` and where to pay it. */
export interface PackCheckoutResult {
  pack: TokenPack
  invoice: Invoice
  next_action: NextAction
}

/** The refund reason of an untouched pack refunded on request (D-1133). */
export type PackRefundReason = 'pack_unused'

/** POST /v1/billing/tokens/buckets/{id}/refund. */
export interface PackRefundResult {
  refund: BillingRefund & { reason: PackRefundReason }
  bucket: TokenBucket
  /** The end of the window the request was made in. */
  deadline: Timestamp
}

/** What a tier selection gives (`quote.tiers`); `purchasable` while the catalogue is approved (`setModules` with `tiers` buys them). */
export interface TierQuoteDetail {
  tiers: string[]
  products: Record<string, string>
  tokens_per_period: number
  free_start_tokens: number
  seats: number
  features: string[]
  modules: string[]
  purchasable: boolean
  status: 'proposal' | 'approved'
}

export interface QuoteLine {
  code: string
  name: string
  name_bn?: string
  suite: string
  kind: ModuleKind | TierKind
  /** `core` always, `selected`, `required` (added for `required_by`), `free`. */
  reason: 'core' | 'selected' | 'required' | 'free'
  required_by?: string
  list_minor: number
  /** After the bundle and pilot discounts; the lines add up to `price_minor` exactly. */
  amount_minor: number
  bundle?: string
  /** An add-on bought in a number (extra seats, POS outlets). */
  quantity?: number
}

/** A priced selection with its tax for one country (tax-inclusive prices: `total_minor` is what the merchant pays). */
export interface Quote {
  currency: Currency
  interval: BillingInterval
  lines: QuoteLine[]
  switched_off: string[]
  bundle?: { code: string; name: string; list_minor: number; price_minor: number; saving_minor: number }
  list_minor: number
  bundle_saving_minor: number
  pilot_discount_minor: number
  price_minor: number
  entitled_modules: string[]
  limits: Partial<Record<LimitKey, number>>
  catalog_status: 'proposal' | 'approved'
  country: string
  issuer: string
  net_minor: number
  tax_minor: number
  total_minor: number
  /** Per month for display (a yearly total / 12). */
  monthly_minor: number
  tax: {
    status: TaxStatus | string
    inclusive: boolean
    code?: string
    name?: string
    rate_bps: number
    label?: string
    /** A paid purchase for this customer would be held for review (a consumer abroad). */
    held?: boolean
    note?: string
    verified_by_adviser: boolean
  }
  /** A quote of v2 tiers (`tiers` in the input; from 2026-12-11). */
  tiers?: TierQuoteDetail
}

/** `purchase`: pay the invoice to start; `scheduled`: starts with the next period; `immediate`; `upgrade`: prorated charge now. */
export type ModuleChangeKind = 'purchase' | 'scheduled' | 'immediate' | 'upgrade' | 'none'

export interface ModuleChange {
  kind: ModuleChangeKind
  added: string[]
  /** End with the period (`remove_at`). */
  removed: string[]
  restored: string[]
  switched_off: string[]
  switched_on: string[]
  remove_at?: Timestamp
  starts_at?: Timestamp
  /** The upgrade's charge for the rest of the period (tax-inclusive). */
  prorated_minor: number
  /** What the next period costs. */
  renewal_minor: number
}

export interface ModulesInput {
  /** The whole selection (core modules are always included; required modules are added). */
  modules: string[]
  /** Free modules to switch off (owlEDU). */
  switch_off?: string[]
  /** For a purchase; a paid selection keeps its interval until it renews. */
  interval?: BillingInterval
  /**
   * Bangladesh: the payer's choice for the invoice (bkash | nagad), or `stripe` to pay the selection by card while the
   * Bangladesh card contingency is offered (`subscription.card_contingency.offered`; from 2026-12-11): a Stripe checkout in
   * the card currency, after which the workspace is on the card rail with these modules.
   */
  provider?: BillingProvider
  tax_profile?: TaxProfileInput
  /**
   * v2 product tiers instead of modules (from 2026-12-11, approved by the founders: D-1130). `setModules` buys them: a
   * purchase invoice (paid by bKash or Nagad in Bangladesh, by card elsewhere); during a paid period a dearer selection
   * starts at once with a prorated charge, a cheaper one with the next period. Send `modules: []` with `tiers`. Errors:
   * 422 `tiers_not_on_sale` (the catalogue is a proposal again), 422 `tiers_by_card_not_offered` (Bangladesh), 409
   * `plan_managed_by_owletly` (the alpha), 422 `tiers_and_modules`.
   */
  tiers?: string[]
  /** Extra seats beyond the highest tier's (Tk 190 / US$4 / A$6 each; D-1134). */
  extra_seats?: number
  outlets?: number
}

/** How a limit's use compares with it (warn first, P2-14: nothing is refused while `enforced` is false). */
export type UsageState = 'ok' | 'near' | 'over' | 'unlimited' | 'unknown'

/** One limit's use (`GET /v1/billing/usage`, from 2026-12-11). */
export interface UsageItem {
  /** seats | orders_per_month | ai_conversations | shield_checks | locations (branches and warehouses in use, from the public beta) | pos_outlets (branches with a POS register, from track B9) — or a limit an operator added. */
  key: string
  label: string
  /** `month`: counted from the start of the month in the workspace's time zone; `now`: a point in time (seats, locations, pos_outlets). */
  period: 'month' | 'now'
  used: number
  /** Absent: unlimited. */
  limit?: number
  /** used / limit, floor (0 when unlimited or unknown). */
  percent: number
  /** `near`: at or above `warn_percent`; `unknown`: the counting module is not running (never a guess). */
  state: UsageState
}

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

export interface ModulesResult {
  subscription: Subscription
  quote: Quote
  change: ModuleChange
  invoice?: Invoice
  next_action: NextAction
}

/** A refund Owletly owes or made (P2-09: back to the paying wallet or card unless the merchant asked in writing for a credit). */
export interface BillingRefund {
  id: ID
  invoice_id?: ID
  /**
   * `duplicate_subscription`, `closed_invoice`, and since 2026-12-11 `pack_unused` (an untouched token pack refunded on
   * request within 3 business days, D-1133; `PackRefundReason`). Open to reasons added later, so a label map keyed by the
   * known reasons keeps compiling: give an unknown reason a generic label.
   */
  reason: 'duplicate_subscription' | 'closed_invoice' | (string & {})
  provider: BillingProvider | 'simulator'
  payment_ref: string
  /** The provider's id of the payment refunded, when it differs from payment_ref (bKash paymentID vs trxID; 2026-12-08). */
  provider_payment_id?: string
  amount_minor: number
  currency: Currency
  status: 'pending' | 'refunded' | 'manual_required' | 'credit_requested' | 'failed'
  provider_refund_id?: string
  failure?: string
  created_at: Timestamp
  updated_at: Timestamp
}

/** GET|POST /public/v1/billing/quote input (no credentials). */
export interface PublicQuoteInput {
  modules: string[]
  switch_off?: string[]
  /** ISO country; default from the currency (BDT → BD, AUD → AU, USD → US). */
  country?: string
  /** Must be the country's billing currency (BD → BDT, AU → AUD, elsewhere USD). */
  currency?: Currency
  interval?: BillingInterval
  /** Price for a consumer (default: a business customer). */
  consumer?: boolean
  /** Price v2 product tiers instead of modules (from 2026-12-11). */
  tiers?: string[]
  extra_seats?: number
  outlets?: number
}

/**
 * The Bangladesh card contingency on the subscription side (D-585 / D-586, dormant until ops switches
 * `billing.bd_card_contingency` on). Buying a plan with `provider: 'stripe'` MOVES the subscription to the card rail:
 * Stripe Billing on the team's Stripe account, invoices issued by `issuer` (Lumetrix · Owletly team) in `currency` (USD),
 * renewed automatically on the card. It is never a way to pay a BDT invoice (those stay bKash / Nagad). When the card
 * subscription ends, the workspace returns to bKash / Nagad.
 */
export interface CardContingency {
  /** A plan can be bought by card now: `billing.checkout(c, plan, { provider: 'stripe' })` (or `checkoutByCard`). */
  offered: boolean
  /** The subscription is on the card rail (renewed by Stripe, invoiced by the international issuer). */
  active: boolean
  provider: 'stripe'
  label: string
  label_bn: string
  currency: Currency
  /** Legal issuer of card invoices ("Lumetrix · Owletly team"). */
  issuer: string
  holder: BillingHolder
  /** The team's Stripe account is configured (or simulator mode). */
  ready: boolean
  mode: ProviderMode
  /** Why a new card purchase is not possible now. */
  reason?: 'credentials_missing' | 'contingency_off' | 'counsel_not_cleared'
  /** Show next to the card option: what changes (currency, issuer, automatic renewal, international card). */
  notice: string
  notice_bn: string
}

/** A plan's price on the card rail (`Plan.card`), present only while the card contingency is offered. */
export interface PlanCardPrice {
  provider: 'stripe'
  amount: MoneyValue
  interval: BillingInterval
  placeholder: boolean
  tax_inclusive: boolean
  /** e.g. "GST-free export" (absent while the tax details are incomplete). */
  tax_label?: string
  issuer: string
  /** The tax details do not support the export treatment yet: ask for Billing → Tax details (business, BIN) first. */
  tax_review_required?: boolean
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
    /** A provider-collected renewal waits for the owner's 3-D Secure confirmation. From 2026-12-03. */
    | 'action_required'
  step: number
  details?: Record<string, unknown>
  occurred_at: Timestamp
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
