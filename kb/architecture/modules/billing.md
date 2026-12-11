# billing — owletly (platform) · Billing module

> Status: Living · Owner: billing team · Created 2026-12-01 · Last reviewed 2026-12-07 (per-module billing, upgrades and refunds, AUD month-end rates; Phase 2 P2a-P2e)
> Manifest: `services/core/internal/modules/billing/module.go` · Version: 0.3.0 · Tier: platform
> Founders' answers of 2026-12-07: B-10, NEW-7, P2-05, P2-14, P2-09, P2-08, Q-7, P1-03, C-06 (D-1049, D-1058-D-1060, D-1084, D-1086, D-1095, D-1101, D-1104) ·
> [ADR-0026 §5](../../adr/0026-alpha-on-production-and-sovereign-stack.md) · price proposal: [`kb/product/pricing.md`](../../product/pricing.md)
> Decision: [ADR-0021](../../adr/0021-payment-providers.md) (Flow A) · Rails: [ADR-0019](../../adr/0019-country-packs.md) country packs ·
> Tax research (not advice, not adviser-reviewed): [`kb/legal/tax-per-market.md`](../../legal/tax-per-market.md),
> [`kb/legal/bangladesh-payments-and-bkash.md`](../../legal/bangladesh-payments-and-bkash.md) · Tax engine: `internal/platform/taxpack` (`contracts.TaxRegimes`, books) ·
> Card contingency (D-585 / D-586): [`stripe-bd-cardholders.md`](../integrations/stripe-bd-cardholders.md), §3.10 below

## 1. Purpose

billing is **Flow A** of ADR-0021: a merchant (tenant) pays **OWLETLY** for its Owletly subscription. It owns the plan
catalog, the one current subscription per workspace, the platform invoices, dunning, owner notices and
entitlements, and maps subscription state onto `platform.tenants` (plan label, `tenant_suspended`).

The **rail follows the workspace's country pack** (via `contracts.Workspace`, never by branching on a country code):

| Pack | Rail | Collection | Currency | Legal issuer (settings) | Who renews and retries |
|---|---|---|---|---|---|
| BD | `bkash` (the Bangladesh rail) | `owletly_managed` | BDT | `issuer_bd`: "patiHash · OWLETLY team" | billing: an invoice and a pay link each cycle, paid by **bKash or Nagad** (the payer's choice; both patiHash merchant accounts, founders 2026-12-02), Owletly-run dunning |
| every other country (INTL) | `stripe` | `provider_managed` | USD (AUD for Australia) | `issuer_intl`: "Lumetrix · OWLETLY team" | Stripe Billing on the team's Stripe account; billing mirrors verified webhooks |
| BD, **card contingency** (dormant; only while `billing.bd_card_contingency` is on, §3.10) | the subscription **moves** to `stripe` | `provider_managed` | USD (`bd_card_contingency_currency`) | `issuer_intl`: "Lumetrix · OWLETLY team" | Stripe Billing, exactly as INTL; back to `bkash` when the card subscription ends |

The collection is chosen by **capability** (`payment.Capabilities.Recurring`), not by provider name: a provider
that runs subscriptions itself is `provider_managed`, any other is paid by link per cycle (`owletly_managed`). Owletly is
presented as one OWLETLY team; entity names appear only as the legal issuer on invoices and the subscription summary
(`legal_issuer`) — counsel item 1 of ADR-0021 decides the final wording, which is a setting.

**Since 0.3 (2026-12-07) every module is billed separately** (§3.11): a workspace picks modules from the catalogue, sees
the tax-inclusive total and pays only for what it uses; adding modules is immediate with a prorated charge, removing
them takes effect at the period end (§3.11.4); money paid twice is refunded to the paying wallet or card (§3.12,
BUG-0571 fixed); the revenue report totals in AUD with month-end rates fetched automatically and approved by a person
before a month closes (§3.13).

Since 0.2 billing also computes **VAT / GST on Owletly's own invoices, country-locked to the issuing entity** (§3.5),
records **refunds as credit notes** (§3.6) and reports **revenue per settlement account and per holder entity** (bKash ·
patiHash, Nagad · patiHash, Stripe · Lumetrix; patiHash = bKash + Nagad) with a reporting-currency total over a dated FX
table and a reconciliation of the levels (§3.7), exposed to ops (`GET /ops/v1/billing/revenue`, `/tax-summary`).

**Owletly's role (founders 2026-12-03, binding):** Owletly is a dashboard / management layer for business owners. Its only revenue is
the business owners' own subscriptions (this module). Owletly never takes, holds, routes or forwards payments from the business
owners' buyers and takes no cut of them: those go straight into the owner's own provider account (`payments`, Flow B). Nothing in
billing touches a buyer payment.

Out of scope: shopper → merchant payments (`payments`, Flow B), the ledger (Owletly's own revenue is not booked in a
tenant's books), usage metering (limits are published; enforcement of quotas belongs to the modules that count),
email delivery (none exists: notices are stored for the console), the tax rates themselves (the platform tax engine
owns them; billing only chooses which of the issuer regime's codes applies), filing returns (the adviser files).

Nothing moves real money: in `OWLETLY_INTEGRATIONS_MODE=simulator` (dev, test) every provider is the `payment`
kind's simulator; live credentials additionally need settings `mode=live` **and** flag `billing.live_mode`
(ADR-0021 gate: counsel items and a sandbox run per rail first).

## 2. Manifest summary

| | |
|---|---|
| Depends on | `identity` (`contracts.Workspace`: profile + country pack, owners) |
| Provides | `contracts.Billing` (`Subscription`, `Entitlements`, `Revenue`, `TaxSummary`; the port also offers ops' optional `Stats`, and since 2026-12-03 `CardContingencyGate` / `CardContingencyDetail` for ops' Bangladesh contingency panel) |
| Uses (optional) | `contracts.TaxRegimes` (books: the effective tax registry with operator overrides); falls back to `taxpack.Builtin()` |
| Consumes | `identity.tenant.created` (starts the trial) |
| Publishes | `billing.subscription.{started,updated,past_due,suspended,reactivated,cancelled}`, `billing.invoice.{issued,paid,voided}`, `billing.payment.failed`, `billing.credit_note.issued` |
| Permissions | `billing.read` (owner, admin, accountant), `billing.manage` (owner only) — see §10 |
| Flags | `billing.auto_refund` (on; kill switch of automatic refunds, §3.12), `billing.suspend_on_nonpayment` (on), `billing.enforce_entitlements` (off), `billing.live_mode` (off), `billing.provider.bkash.enabled` (on), `billing.provider.nagad.enabled` (on) — per-provider kill switches of the Bangladesh rail (2026-12-02); `billing.bd_card_contingency` (**off**; global or per workspace) — the Bangladesh card contingency (2026-12-03, §3.10) |
| Actions | 0.3: `billing.set_modules`, `billing.enrol_pilot`, `billing.end_pilot`, `billing.migrate_to_modules` (global), `billing.list_refunds` (global), `billing.resolve_refund` (dangerous), `billing.fetch_fx_rates`, `billing.list_fx_proposals`, `billing.review_fx_rates`, `billing.close_month` (dangerous), `billing.list_revenue_months` (all global); earlier: `billing.set_plan`, `billing.extend_trial`, `billing.mark_invoice_paid` (dangerous), `billing.void_invoice` (dangerous), `billing.run_dunning` (global), `billing.sync_from_stripe`, `billing.reactivate_tenant`, `billing.set_fx_rate` (global), `billing.list_fx_rates` (global), `billing.record_refund` (dangerous), `billing.record_vds_certificate`, `billing.review_tax_profile` |
| Jobs | `billing.sweep` (every hour) → `billing.tenant` (one per workspace needing attention); `billing.refund` (one per refund owed, §3.12); `billing.fx_fetch` (every 6 hours, §3.13); `billing.usage_check` (every hour, §3.11.8) |
| Integrations | `payment.bkash`, `payment.nagad`, `payment.stripe` (kind owned by `payments`), with the team's PLATFORM credentials |
| Metrics | `billing_invoices_issued_total{rail,kind}`, `billing_invoices_paid_total{rail}`, `billing_payments_failed_total{rail}`, `billing_webhooks_total{provider,outcome}`, `billing_subscription_transitions_total{to}`, gauges `billing_subscriptions{status}`, `billing_mrr_minor{currency}` (refreshed by health) |

## 3. Domain model

### 3.1 Plans (settings)

The catalog is the global setting `plans` (editable in ops): `{code, name, name_bn, description, prices
{CUR: {amount_minor, interval, placeholder}}, trial_days, entitlements {modules[], limits{seats, orders_per_month,
ai_conversations, shield_checks}}}`. Defaults (PRD v2 §10; international prices are flagged `placeholder`):

| Code | BDT / month | USD | AUD | Modules (platform tier is always on) | Limits (seats / orders / AI / shield) |
|---|---|---|---|---|---|
| `free` | Tk 0 | 0 | 0 | core (books, stock, crm, sales, payments) + closer, checkout | 1 / 50 / 100 / 50 |
| `closer` | Tk 1,490 | 12 | 19 | core + closer, checkout | 3 / ∞ / 500 / 100 |
| `shield` | Tk 1,490 | 12 | 19 | core + shield | 3 / ∞ / 100 / 1,000 |
| `books_stock` | Tk 1,490 | 12 | 19 | core | 3 / ∞ / 100 / 50 |
| `growth` (trial plan, 14 days) | Tk 4,990 | 39 | 59 | core + closer, checkout, shield, live, pulse, try, play | 5 / ∞ / 1,000 / 1,000 |
| `scale` | Tk 14,990 | 119 | 179 | as growth | 20 / ∞ / 10,000 / 10,000 |

A plan is offered to a workspace only in its billing currency. The settings rules that JSON Schema cannot express
(unique codes, a free `free_plan`, an existing `trial_plan`, ascending unique dunning days, one prefix per rail,
issuer names and time zones) are checked on every read: a broken catalog answers **503 `billing_settings_invalid`**
and degrades health instead of charging a wrong price.

### 3.2 Subscription lifecycle

```
            identity.tenant.created / first /v1/billing call
                              │
                     trialing (trial_plan, trial_days)
         buy a plan ─────────┼────────── trial ends (trial_end_action)
   (subscribe invoice paid / │            downgrade_to_free → active on free
    Stripe checkout verified)│            require_payment  → active + renewal invoice
                             ▼
                          active ── period end (owletly_managed) → renewal invoice (+ pay link)
                             │                 cancel_at_period_end → cancelled (free plan)
          invoice unpaid one day after the due date
                             ▼
     past_due ── reminders on dunning_schedule_days [0, 3, 7] ── last reminder ──► grace
                                                                                    │ + grace_days (7)
     payment (any time) ◄────────────────────────────────────────────────────── suspended
     → active, tenant active again (billing.subscription.reactivated)          (tenant_suspended path)
```

* **Day 0** is the invoice's due date (`payment_terms_days` after issue, default 0): reminder 0 is stored and the
  banner says "due", the subscription is still `active`. **Day 1**: `past_due` (`past_due_since` = the due date).
  Reminders on days 3 and 7; at the last reminder `grace` (final notice with the suspension date); at
  `last reminder + grace_days` (day 14) **suspended** when flag `billing.suspend_on_nonpayment` is on (default),
  otherwise a single `suspension_skipped` record and the workspace stays in `grace`.
* Suspension goes through the **existing `tenant_suspended` path**: `platform.tenants.status = suspended`
  (Deps.Platform.Tenancy), committed in the same platform transaction as the subscription change, its event and
  audit record. It never touches module enablement (identity, ops, billing stay enabled).
* **A payment ends dunning at any stage**; a billing suspension is lifted at once (tenant `active`,
  `billing.subscription.reactivated`), and a period that already ran out restarts at the payment. A suspension
  made by an operator for another reason is **never** lifted by billing (`suspended_by_billing`).
* **Plan changes** (proration policy): on the bKash rail a paying workspace's change applies at the **next cycle**
  (`pending_plan_code`; the renewal invoice is for the new plan); a trialing, free or cancelled workspace buys the
  plan **now** (a `subscribe` invoice; unpaid ones are voided after `checkout_invoice_ttl_days`, without dunning).
  On the Stripe rail see §6.2.
* **Cancel** = at the period end (the trial runs out too); the workspace then lands on `free_plan` with status
  `cancelled`. **Resume** clears it (Stripe: through the customer portal, §12).
* A late sweep takes every overdue step at once; every step is idempotent (state checks under `FOR UPDATE`,
  dunning records unique per `(tenant, dedupe_key)`).

### 3.3 Invoices

* The prefixes are `OWL-BD` / `OWL-INT` (D-736: starting the series mid-year is acceptable). Changing a prefix in
  `invoice_prefixes` starts its own gapless series for new invoices; issued numbers never change.
* Numbers are `<prefix>-<year>-<seq ≥6 digits>` — `OWL-BD-2026-000001`, `OWL-INT-2026-000001` — **gapless per
  rail and year**: the counter row (`billing.invoice_sequences`) is incremented with `UPDATE … RETURNING` inside the
  transaction that inserts the invoice, so a rollback releases the number and concurrent issues serialise. A voided
  invoice keeps its number. The year is taken in the issuer's time zone (`issuer_*.timezone`).
* Kinds: `subscribe` (plan purchase), `renewal` (next period; dunning applies), `provider` (a Stripe invoice
  mirrored when `invoice.paid` / `invoice.payment_failed` arrives, numbered on the international sequence).
* Statuses: `open` → `paid` | `void` (`draft` and `uncollectible` are reserved). The legal issuer is copied onto
  every invoice when it is issued.
* **Waiting for the customer (2026-12-03, BUG-0567, §6.2.1).** An open `provider` invoice whose card renewal the issuer
  wants authenticated (3-D Secure) carries `action_required_at` and `action_url` (Stripe's hosted invoice page); the API
  shows `action_required: true` and the link while it is open, and clears both when the invoice is paid or voided.
* Every open Owletly-collected invoice has a **stable public pay link** `GET /public/v1/billing/pay/{token}`: each
  click reuses the open provider attempt while its hosted page is valid, otherwise opens a new attempt (attempt
  number in the idempotency key `owletly:<tenant>:invoice:<invoice id>:<n>`). It works while the workspace is
  suspended (see §10).

### 3.4 Entitlements

`contracts.Billing.Entitlements(tenant)` returns the plan's modules and limits (a workspace without a subscription
row gets the trial plan's, so workspaces that predate billing keep every module). With flag
`billing.enforce_entitlements` on (default **off**: advisory in dev), every plan change makes the plan's modules —
plus their `DependsOn` closure — the workspace's enabled modules through `Tenancy.SetModuleEnabledTx`;
platform-tier modules (identity, ops, billing) are never touched.

### 3.5 Tax on Owletly's invoices (0.2, country-locked)

**Not tax advice.** The research ([`tax-per-market.md`](../../legal/tax-per-market.md)) is unreviewed; every rule carries
`decision_required` / `verified_by_adviser` and every invoice snapshot says whether an adviser verified it.

| Issuer (holder) | Issuer country (setting) | Customer | Rule (setting `tax.rules`) | Default code | Title |
|---|---|---|---|---|---|
| patiHash (bKash rail) | `issuer_bd.country` = **BD** (schema-locked) | BD | `BD.domestic_code` ∈ `VAT15` \| `VAT5` \| `VATEX` (C-BD-6) | `VAT5` since 2026-12-07 (P1-03, D-1049: IT-enabled services; not adviser-verified, CF-01 / CF-04; `VAT15` before) | "Tax Invoice" (Mushak-6.3) |
| patiHash | BD | any other country | — | **refused** (`billing_country_locked`) | — |
| Lumetrix (Stripe rail) | `issuer_intl.country` = AU (never BD) | AU | `AU.domestic_code` | `GST10` | "Tax invoice" |
| Lumetrix | AU | elsewhere, business, no AU establishment (or operator-reviewed) | `AU.foreign_code` | `GST_EXPORT` 0 % (s.38-190 item 2) | "Tax invoice" |
| Lumetrix | AU | elsewhere, evidence missing / AU establishment | `AU.foreign_fallback_code` | `GST10` (C-AU-3) | "Tax invoice" |
| Lumetrix | AU | BD | — | **refused** (`billing_country_locked`) | — |
| Lumetrix | AU | BD, **card contingency only** (a checkout under `billing.bd_card_contingency`, or a subscription marked `bd_card`; §3.10) | `AU.foreign_code` with the evidence, else **held for review** (never the fallback) | `GST_EXPORT` 0 % | "Tax invoice" |

* **The regime is the issuer's** (`taxpack.Registry.For(issuer.country)`, operator overrides through `contracts.TaxRegimes`),
  materialised at the invoice date (`Regime.At`). Billing never edits a rate; it chooses one of the regime's own sales codes, and
  the **country lock** holds three times: the settings schema offers only that country's codes (`tax.rules.BD.domestic_code =
  GST10` is refused at write time), the read-time rules re-check (`tax_country_locked` → 503 `billing_settings_invalid`), and the
  decision checks the code against the effective registry (`Regime.CheckCode`, 422 `tax_country_locked`). The workspace's country
  (pack) selects domestic vs foreign; its currency or rail never selects a regime.
* **Issuer not registered** (`issuer_*.tax_registered = false`): no tax, plain "Invoice" (`tax_status not_registered`). **Issuer
  country without a regime**: `UNCONFIGURED`, no tax, footer "No tax has been calculated…" (`tax_status unconfigured`); never a
  fallback to BD or AU.
* **Price basis** per currency (`tax.price_basis`; since 2026-12-07 every default is **inclusive**, P2-05 "tax inclusive"; USD was exclusive before): inclusive carves the tax out
  of the catalog price (the Tk 4,990 plan at VAT15 → net Tk 4,339.13 + VAT Tk 650.87; at VAT5 → net Tk 4,752.38 + VAT Tk 237.62), exclusive adds it. Computed by `Regime.Compute`:
  half up; BD per line, AU per document (ATO total invoice rule). `net + tax = total` is a database CHECK.
* **Snapshot** (`billing.invoices.tax`, immutable): status, regime + version + status, code, name, rate, treatment, inclusive,
  rounding, the rule that applied and why, issuer and buyer (name, address, country, BIN / ABN label and value, declarations),
  `buyer_details_required` / `missing`, the regime's required fields (Mushak-6.3 list), footer, source URL / ref / date / confidence,
  `verified_by_adviser`, provider tax-rate ids, warnings. Columns `tax_regime`, `tax_country`, `customer_country`, `tax_code`,
  `tax_rate_bps`, `tax_inclusive` feed the reports. Lines carry `tax_code`, `tax_rate_bps`, `net_minor`, `tax_minor`, `gross_minor`.
* **Numbering**: BD invoices restart per fiscal year (July–June; `issuer_bd.fiscal_year_start_month = 7`; the year in the number
  is the fiscal year's start), international ones per calendar year.
* **Buyer details** (`billing.tax_profiles`, owner: `GET|PUT /v1/billing/tax-profile`, or `tax_profile` in the checkout body):
  legal name, address, tax id, business status, BD **withholding entity**, **Australian establishment**. A plan purchase is
  refused (422 `tax_profile_required` with `missing`) when the regime requires buyer details on that invoice (BD above Tk 25,000;
  AU at A$1,000 or more; a business export needs its tax id); a consumer abroad is refused (422 `tax_review_required`) until ops
  runs `billing.review_tax_profile`. Renewals are always issued; a missing detail becomes a warning on the invoice.
* **VAT withheld at source** (BD VDS, C-BD-3): a declared withholding entity's invoice is issued in full with
  `vds_withheld_minor` = its VAT and `vds_status pending`; the pay link charges `amount_due_minor` (= total − withheld) and the
  payment check compares the captured amount with it. The invoice is **paid** when the net arrives — no dunning on the VAT part —
  and the Mushak-6.6 certificate is recorded later (`POST /v1/billing/invoices/{id}/vds-certificate`, or action
  `billing.record_vds_certificate`) → `received`. Not applied to exempt / zero-rated codes.
* **Stripe rail**: before a subscription Checkout Session billing ensures one provider **tax rate** per
  (regime, code, rate, inclusive) (`payment.TaxRates.EnsureTaxRate` → `POST /v1/tax_rates` with `display_name`, `percentage`,
  `inclusive`, `country`, `tax_type`, metadata `owletly_tax_key`), reuses it from `billing.provider_tax_rates` (simulator rates are
  never cached), and attaches it as `line_items[0][tax_rates][0]`. Stripe charges it on every renewal; the verified
  `invoice.paid` / `invoice.payment_failed` events carry `total_excluding_tax`, `tax`, `total_tax_amounts`, which billing mirrors
  (`tax_status provider`) and compares with the expected tax (a difference > 1 minor unit is a warning on the invoice).
* **Legacy**: invoices issued before 0.2 keep `tax_status legacy`, `net_minor` NULL (= total) and tax 0; nothing rewrites them.

### 3.6 Refunds (credit notes)

Refunds are made on the provider (bKash or Nagad merchant panel, Stripe dashboard) or by bank transfer and **recorded** with action
`billing.record_refund {invoice_id, amount_minor, reference, reason, off_platform?}` (dangerous): a credit note with its own gapless
number (`<rail prefix>-CN-<year>-<seq>`), the original invoice's number and date, the nature of the adjustment, the tax effect pro rata
to the invoice (the last refund takes the remainder, so credit notes never exceed the invoice's tax), the recipient (flagged when the tax
effect exceeds `tax.rules.<cc>.credit_note_recipient_threshold_minor`, BD s.52: Tk 5,000), and `billing.credit_note.issued`. Only paid
invoices; never more than the total; one record per (invoice, reference). The refund leaves the **settlement account that collected
the invoice** (credit note `account`), so that account's rules apply unless `off_platform`: bKash within `bkash.refund_window_days`
(60) of the payment and at most `bkash.max_partial_refunds` (10); Nagad only within `nagad.refund_window_days` when an operator set
one (0 = unknown, not enforced — Nagad's rules are not researched) and always with a warning that the refund is made in the Nagad
merchant panel. Invoices paid net of VAT withheld at source are refused
(`vds_refund_manual`: handled with the adviser).

### 3.7 Revenue by settlement account and holder entity

`contracts.Billing.Revenue(RevenueQuery{From, To, ReportingCurrency, Holder, Account, Currency})` (ops: `GET /ops/v1/billing/revenue`,
CSV with `?format=csv`) reads every tenant's invoices and credit notes in one platform read transaction and aggregates (pure
`buildRevenue`) on **two levels that always reconcile** (founders, 2026-12-02):

| Settlement account (`account`) | Holder entity (`holder`) | Rail |
|---|---|---|
| `bkash` — bKash merchant account | `patihash` — patiHash · OWLETLY team (BD) | Bangladesh (`bkash`) |
| `nagad` — Nagad merchant account | `patihash` | Bangladesh (`bkash`) |
| `stripe` — Stripe account | `lumetrix` — Lumetrix · OWLETLY team (AU) | international (`stripe`) |

* An invoice's **account** is the provider that collected it (`invoices.provider`, set on payment, or by the operator's
  `mark_invoice_paid {account}`); an unpaid invoice is shown under the account it was last offered on, else the rail's default —
  it may move to its holder's other account when paid, its holder never changes. A refund leaves the account that collected the
  invoice. Names and time zones come from the issuer settings (the holder is the rail's issuer).
* Groups: account × currency × plan × month in the holder's time zone (`rows`), account × currency (`by_account`), holder × currency
  (`by_holder` = the sum of its accounts), currency (`by_currency` = the sum of the holders). Filters: `holder`, `account` (a legacy
  `holder=bkash|stripe` is read as the account), `currency`.
* **Figures** (group currency, minor units): invoiced (issue date; total / net / tax; an invoice voided in its own month never counts,
  one voided in a later month counts in its issue month and is **reversed in the month it was voided** — `voided_minor`,
  `voided_net_minor`, `voided_tax_minor`, `voids` — so a closed month never changes; founders' P2-08, 2026-12-08), collected (payment date: cash
  received = total − VAT withheld), VAT withheld (paid VAT, never a receivable), tax collected (incl. withheld), refunded (credit-note
  date; total / tax), outstanding (owed at `To`, under the month of issue), **net revenue excluding tax** (paid nets − refund nets),
  counts. Tax per **holder** × regime × currency (`tax_by_regime`, legacy invoices under `LEGACY`) is never netted across regimes
  (C-REV-2) and never split by account: the VAT is patiHash's whichever of its wallets collected the money.
* **MRR / ARR** per holder × currency (holder-level only: a Bangladeshi payer chooses bKash or Nagad at every payment): current active
  / past_due / grace subscriptions, yearly / 12; net excludes the VAT / GST of each subscription's latest invoice (inclusive bases).
  A subscription's `amount_minor` is always the catalog **price** per interval (paying a purchase invoice stores the price, not
  the taxed total — with an exclusive basis the total used to carry the VAT into MRR net and into a renewal priced from it;
  adversarial review 2026-12-02, `TestReviewSubscriptionAmountIsThePriceNotTheTaxedTotal`).
* **Reporting total** (`reporting.currency`, default **AUD** since 2026-12-07, P2-08; USD before): each currency converted at the latest rate of the platform FX table
  (`billing.fx_rates`, 8-decimal rates, `billing.set_fx_rate`, audited with before / after) dated on or before the end date — the
  direct pair, or the reverse pair inverted when it is newer — half away from zero honouring both currencies' exponents. Rates used are
  listed; a currency without a rate is **left out and named** (`complete: false`). Labelled a **management view (not statutory)**.
  Conversions are made per account × currency and summed upwards, so `total.by_account` adds up to `total.by_holder` and that to the
  total **exactly** (no rounding drift between levels); holder rows also carry converted MRR / ARR.
* **Reconciliation** (`reconciliation {balanced, checked, mismatches}`) re-checks every level figure by figure: detail rows → account,
  accounts → holder, holders → currency, converted accounts → holders → total (MRR too). `balanced: false` is a defect to report.
* `TaxSummary` (ops: `/tax-summary`) is the filing-support view: holder entity × regime country × regime × code × rate × currency × month —
  taxable value and output tax of invoices issued, tax on invoices paid, VAT withheld, certificates pending, credit notes, net tax,
  `verified_by_adviser`; legacy invoices are counted apart.

### 3.8 bKash collection rules (research)

From [`bangladesh-payments-and-bkash.md`](../../legal/bangladesh-payments-and-bkash.md) §3 (setting `bkash`, with `source_note` and
`verified_by_adviser`): collection is a **pay link per cycle** (`collection_mode` enum has only `pay_link_per_cycle`): every payment is
authorised by the merchant with wallet number, OTP and PIN on bKash's page; nothing is debited automatically and Owletly runs no charge
attempts of its own (bKash Subscription Payment / Direct Charge need enablement, fixed amounts and counsel: R5, R6, Q2, Q6). The
subscription view carries `collection_notice` (English and Bangla; the VDS instruction when declared). Optional cap
`max_payment_minor` (422 `payment_amount_over_limit`); bKash's own limit errors are shown as returned (R11). Refund window and partial
refund limit as §3.6 (R8). Records are kept (no deletion; Bangladesh: 12 years, R16).

### 3.9 Bangladesh: bKash or Nagad (founders, 2026-12-02)

patiHash holds a bKash **and** a Nagad merchant account; a Bangladeshi workspace pays each Owletly invoice with either, its choice at pay
time. Both providers (`countrypack.BillingProviders`: `[bkash, nagad]`, bKash the default) are **enabled by default** (flags
`billing.provider.<name>.enabled`, on; per workspace or global) and each is **ready** only once its PLATFORM credentials are complete in
billing's global settings (`credentials.bkash.*`; `credentials.nagad.{merchant_id, merchant_number, merchant_private_key,
pg_public_key}` write-only and masked, `base_url` operator-only) — or in simulator mode. The subscription view lists them
(`pay_providers`: name, labels, account label, `holder_entity` (the public issuer; the internal `holder` entity is no longer
serialised to merchants since 2026-12-08, B-01 — revenue reports for operators keep it; likewise the issuer's internal `entity` is left out of every served issuer — the subscription's `issuer` and invoices' `legal_issuer` — since 2026-12-11, while the invoice's stored snapshot keeps it), `enabled`, `ready`, `usable`, `reason`
killed | credentials_missing) and the
collection notice names the usable wallets ("bKash or Nagad"). Choice: `POST /subscription/checkout|change-plan {plan_code, provider}`
and `POST /invoices/{id}/pay {provider}` (or `?provider=`), the public pay link `?provider=` (invoices carry `pay_urls.{bkash,nagad}`);
no choice = the invoice's last provider when usable, else the first usable one. 400 for another rail's provider, 503
`provider_disabled` (killed) / `provider_not_ready` (no credentials) / `payment_provider_unavailable` (none usable — refused before a
purchase invoice is issued). The issuer, invoice sequence and BD VAT rules are the rail's, unchanged: only the settlement account
differs. The open attempt is reused only on the same provider; switching opens a new attempt and the return link names its provider,
so the right provider is pulled. A payer who completes **both** (Nagad captures at once) is never charged silently: the second capture
is pulled (never executed) and recorded as unapplied money on the account that received it, with a `payment_unapplied` notice
(`?result=unapplied`). Nagad rules (setting `nagad`: `max_payment_minor`, `refund_window_days` 0 = unknown, `source_note`,
`verified_by_adviser` false): Nagad's merchant terms, fees, limits and refund window were **not researched** — configuration, never a
settled rule.

### 3.10 Bangladesh card contingency — the subscription side (Flow A; founders 2026-12-03, D-585 / D-586; **dormant**)

bKash and Nagad stay the Bangladesh rails. If either rejects Owletly, operators switch it off (`billing.provider.<name>.enabled`) and turn
on **`billing.bd_card_contingency`** (global, or per workspace for a pilot; default **off**). While it is off **nothing changes for
anyone**: a Bangladeshi workspace never sees the card (D-508 holds), a `provider: "stripe"` request takes the usual path and is refused
as before (400), and no other country is affected. The shopper side (cards for buyers through the merchant's own SSLCommerz store) is
a separate switch in `payments` (`payments.bd_card_contingency`); this section is only the business owner paying **its own Owletly
subscription** by Visa / Mastercard. Research: [`stripe-bd-cardholders.md`](../integrations/stripe-bd-cardholders.md); runbook:
[`payments.md`](../../runbooks/payments.md) §3.3 and §10.5.

**The model — the subscription moves to the card rail (chosen).** While the switch is on, a Bangladeshi workspace may buy a plan by
card; once Stripe confirms, its subscription **becomes a Lumetrix subscription**, exactly like an international workspace's: rail
`stripe`, `provider_managed` (Stripe Billing renews and retries), currency `bd_card_contingency_currency` (USD), legal issuer **and**
holder Lumetrix · OWLETLY team, settlement account `stripe`, invoices mirrored from Stripe's verified invoices on the **international
sequence** (`OWL-INT-<calendar year>-…`), tax under Lumetrix's regime (AU GST). The subscription carries `contingency = 'bd_card'`.

| | A. patiHash BDT invoice paid by a Stripe one-off payment | **B. The subscription moves to the Lumetrix / Stripe rail (chosen)** |
|---|---|---|
| Who issues, who receives the money | patiHash issues, **Lumetrix's** Stripe account receives: issuer ≠ holder, an intercompany receivable, Lumetrix collecting for patiHash (an agency arrangement that needs the P1-16 agreement first) | Lumetrix issues **and** receives: one entity per invoice, no money crosses between the entities |
| Tax | patiHash's BD VAT (Mushak-6.3) on money received offshore by another entity | Lumetrix's own regime: an export to an overseas business (`GST_EXPORT`) only with evidence, else held (ADR-0022 G3) |
| Revenue report | breaks the rule "an invoice's holder is its rail's issuer" (patiHash's invoice in Lumetrix's account) | unchanged rules: account `stripe`, holder `lumetrix`, the levels reconcile |
| Currency, renewal | BDT through Stripe adds a 2 % conversion; a new one-off payment every cycle, Owletly-run dunning | USD (research §3); Stripe renews automatically; the same grace / suspension clock as every card subscription |
| Code | a second collection path for Bangladeshi invoices | the existing Stripe rail (§6.2), plus the rail switch and its return |

B keeps tax, issuer and revenue-holder attribution correct by construction and is the legally cautious choice: no entity ever collects
another entity's invoice. Its open questions are counsel's (Lumetrix's Bangladeshi exposure, legal Q14 and decision report P1-16; the
Bangladesh Bank card limits for a business paying a foreign SaaS), which is why live use is gated (below).

**What the merchant sees** (API; the console UI is not built yet, §12): `GET /v1/billing/subscription` → `card_contingency` (present
only while the card is offered to this Bangladeshi workspace, or while it is on the card rail): `offered`, `active`, `provider: stripe`,
`currency`, `issuer`, `holder`, `ready`, `mode`, `reason` (`credentials_missing` | `contingency_off` | `counsel_not_cleared`) and a
`notice` (English and Bangla: renews automatically on the card in USD, invoices from Lumetrix instead of patiHash, the card must be
enabled for international online payments, the bank's own charges and Bangladesh Bank limits apply). `GET /v1/billing/plans` → each paid
plan carries `card {amount, interval, tax_label, issuer, tax_review_required}` while offered. `pay_providers` is unchanged (bKash and
Nagad): **the card never pays a BDT invoice** — it replaces the patiHash subscription. Buying: `POST /subscription/checkout` or
`/change-plan` with `{plan_code, provider: "stripe"}` (or `"card"`) → a Stripe Checkout `next_action`. **Modules too** (since 2026-12-11,
review gap): `POST /subscription/modules {modules, switch_off, interval, provider: "stripe"}` → the same Stripe Checkout for the selection
priced from the catalogue in the card currency (`contingency.go` `cardModules`; quote first with `POST /quote {…, provider: "stripe"}` →
the USD total, the international issuer and the export tax, `tax.held` without the evidence). A selection with nothing to charge (the
pilot before charging) takes the workspace's own rail.

**Lifecycle.**

1. **Checkout** (`contingency.go` `cardChoose`), only while offered (pack lists `stripe` in `BillingProvidersGated` — Bangladesh only —,
   the switch is on for the workspace, and the counsel gate passes). Allowed **also while an invoice is unpaid** (that is what the
   contingency is for: merchants who cannot pay by wallet). The tax decision must pass first (below). A Stripe customer on the **team's**
   account (no `Stripe-Account` header: Owletly sells its own subscription; customer metadata `owletly_contingency=bd_card`, `owletly_country=BD`),
   then a Checkout Session in subscription mode with `billing_address_collection=required` (country evidence), the export tax rate, and
   subscription metadata `owletly_plan`, `owletly_ref`, `owletly_contingency`, `owletly_country`. Trial: a Owletly trial keeps its remaining days; a
   paid-up bKash / Nagad period runs out first (the card starts billing at its end); otherwise (free plan, cancelled, an open or overdue
   BDT renewal invoice) the card is charged at once. Audited (`billing.card_contingency.checkout`, with the counsel state). The
   workspace stays on its own rail until Stripe confirms.
2. **Adoption** (verify before trust, D-057): only a subscription **pulled** from Stripe (`RetrieveSubscription`, after a verified
   webhook or the return link's session pull) of the workspace's own customer on the team's account and carrying Owletly's contingency
   marker moves the workspace (any of its card checkouts: a merchant who opened two and paid the older one is charged, so that one is
   adopted): rail `stripe`, `provider_managed`, `contingency = bd_card`; every open invoice of its own
   rail is voided `superseded_by_card` (the card period covers it — a paid-up period was a trial, so nothing is voided then); owner notice
   `card_contingency_started`; audit `billing.card_contingency.adopted` (rail, issuer, holder, voided invoices). Stripe does not order its
   events: an `invoice.paid` that arrives before the subscription events first adopts the pending checkout, then is mirrored (never
   ignored and lost). Money is never dropped: a checkout completed after the switch was turned off is still adopted.
3. **Renewals, failures, dunning**: exactly the Stripe rail (§6.2): `invoice.paid` / `invoice.payment_failed` mirrored on `OWL-INT`, a
   failure starts the same grace / suspension clock. Plan changes and cancel / resume / portal as §6.2.
4. **Switch off** (or the counsel gate closes): new card purchases and card plan changes stop at once (503 `card_contingency_off`, `meta.reason`);
   **running card subscriptions continue** (founders' question Q-F2) and can be cancelled; the view says so.
5. **Return**: when the card subscription ends (Stripe `customer.subscription.deleted`), the workspace returns to its own rail — `bkash`,
   `owletly_managed`, BDT, free plan, cancelled, `contingency` cleared (the Stripe customer id is kept for a later card stint); owner notice
   `card_contingency_ended`; audit `billing.card_contingency.ended`. Its next purchase is a patiHash BDT invoice again.

**Tax** (`decideTax` with `CardContingency`; not tax advice). The ADR-0022 country lock is relaxed for **exactly one row** — international
issuer → Bangladeshi customer — and only for a checkout under the switch or a subscription already marked `bd_card` (never the reverse,
never another country). Under it the export rule is strict: `GST_EXPORT` (0 %) only with the documented evidence — a declared business,
its tax id (the BIN; buyer details required on the invoice) and no Australian establishment, or an operator review
(`billing.review_tax_profile`); **otherwise the purchase is held for review** (422 `tax_review_required`), never the domestic `GST10`
fallback. Every contingency invoice's snapshot carries the warning that the treatment awaits counsel and the adviser (ADR-0022 G3, legal Q14).

**The counsel gate.** "Live" = live integrations **and** settings `mode = live` **and** flag `billing.live_mode`. In live mode the
contingency is refused unless the global setting **`bd_card_contingency_counsel_cleared`** is true (default false; ops requires a reason to
set it, audited with the settings write): (a) ops refuses `PUT /ops/v1/flags/billing.bd_card_contingency {value: true}` with 422
`counsel_not_cleared` (the message is the counsel warning; logged and audited `ops.flag.refused`); (b) at run time billing hides the card and
answers a card checkout 503 `provider_disabled` (`meta.reason = counsel_not_cleared`, logged). An allowed live use logs the warning and the
checkout's audit record carries it. Test and simulator modes move no money and need no clearance.

**Ops.** `GET /ops/v1/payments/contingency` (ops.md §5) shows every switch and this module's side through the port extensions
`CardContingencyGate(ctx) (live, counselCleared, warning, err)` and `CardContingencyDetail(ctx)` (currency, issuer, holder, account, invoice
prefix, mode, the counsel gate, readiness of the team's bKash / Nagad / Stripe platform accounts, the workspaces on the card rail by status).
Health shows `bd_card_contingency {switch_global, currency, live, counsel_cleared, blocked_by_counsel}` (informational, never degrades).

### 3.11 Per-module billing (0.3, 2026-12-07; B-10, NEW-7, P2-05, P2-14, P2-09)

**The catalogue** (setting `catalog`, global, ops-editable; `catalog.go`). Every product and every future suite is a module
(NEW-7) with a `kind`:

| Kind | Meaning | Default modules |
|---|---|---|
| `core` | what every workspace needs: always included, never removable, priced once | `base` (books, stock, crm, sales, payments; 3 seats) |
| `paid` | billed per module; `requires` adds dependencies (closer → checkout, live → closer) | checkout, closer, shield, connect, pulse, live, play, try; `pos` listed `coming_soon` (Phase 3) |
| `free` | free and optional: on unless the owner switches it off (B-10) | `edu` (owlEDU) |

Each module names the platform modules it switches on (`modules`), its limits (summed over the workspace's modules: base
3 seats, closer 1,000 AI conversations, shield 1,000 checks) and a **monthly, tax-inclusive price per currency** (BDT,
USD, AUD; minor units). **Bundles** (`social_seller`, `multichannel`, `suite`) are optional discounts: the bundle with the
largest saving whose modules are all selected replaces their list prices. A yearly selection costs `annual_months` (10)
months. The default prices are engineering's **proposal** ([`pricing.md`](../../product/pricing.md)); `catalog.status`
stays `proposal` until an operator records the founders' approval (`approved_by`, `approved_on`). Read-time rules (503
`billing_settings_invalid`): unique codes, at least one core module, every sold module priced in every catalogue
currency, free modules unpriced, known requirements without cycles, bundles of paid modules no dearer than their sum,
exactly one modular plan.

**The quote** (pure `CatalogSettings.quote`): core modules + the selection + what it requires + free modules not switched
off; each line carries its `reason` (core, selected, required with `required_by`, free), its list price and its amount
after the bundle and pilot discounts, **allocated so the lines add up to the total exactly** (the rounding remainder on the
largest line). The tax is then decided exactly as an invoice's (`decideTax`, per-line rounding in Bangladesh, per document
in Australia): `TaxedQuote` = `net_minor + tax_minor = total_minor`, `tax.label` ("includes VAT 5 %"). Coming-soon modules
answer 422 `module_not_available`, an unknown code 400, a currency without prices 422 `currency_not_offered`, a non-free
module in `switch_off` 422 `module_not_optional`. **Modules a workspace already holds** (its items) stay priceable when an
operator pauses their sale (`coming_soon`) or removes them from the catalogue or a currency (`QuoteInput.Held`: the
catalogue price when there is one, else the item's stored price per interval): renewals, the configurator and the
preview keep working for that workspace, and it may keep or drop the module, while nobody else can buy it (money review
2026-12-08: a paused module used to fail every renewal sweep of its holders, who were then served unbilled).

#### 3.11.1 The modular plan and its items

The plan `modules` (`modular: true`) is the subscription envelope (rail, period, status, dunning, invoices) whose price
and modules come from **`billing.subscription_items`** (one row per module: `active`, `removing` with `remove_at` = the
period end, or `scheduled` for the next period). `subscriptions.amount_minor` of a modular subscription is the price the
next period renews at. `subscriptions.opted_out` keeps the free modules switched off (on any plan).

#### 3.11.2 The configurator: `POST /v1/billing/subscription/modules` (owner)

| Workspace | What happens |
|---|---|
| trialing, free, cancelled, or on no paid plan | a **purchase** invoice (kind `subscribe`, plan `modules`, one line per module with `code` and `list_amount_minor`); the modules start when it is paid (`next_action` = the pay link; the payer picks bKash or Nagad) |
| a paid **ladder** plan (legacy) | the paid period is kept: the modules are `scheduled` and `pending_plan = modules`; the renewal starts them, priced per module |
| a pilot before charging, or any selection that costs nothing | started at once |
| a paid modular plan | **added modules at once with a prorated charge** (an `upgrade` invoice: (new price − old price) × the rest of the period ÷ the period, half up, split over the added modules' lines; the modules start when it is paid, at once when nothing is due, e.g. a bundle making the selection no dearer); **removed modules at the period end** (`removing`, still entitled, not renewed); removals cancelled by re-adding (`restored`); free modules switched at once |
| unpaid (past_due, grace, suspended) | 409 `subscription_unpaid` |
| the admin-only `alpha` plan | 409 `plan_managed_by_owletly` |

A second call with the same selection reuses the open purchase or upgrade invoice; another selection voids it
(`superseded`). Unpaid purchase and upgrade invoices are voided after `checkout_invoice_ttl_days` without dunning. An
upgrade still open when its period renews is voided by the renewal (`period_ended`; the new period was priced without its
modules), and a payment of an upgrade for a period that has already renewed is never applied: the invoice is voided and
the money owed back as a payment for a closed invoice (§3.12; an operator cannot mark it paid, 409
`invoice_period_ended`). A paid
interval cannot change mid-period (422 `interval_change_at_renewal`). Every change is audited
(`billing.subscription.modules_changed | modules_upgraded | modules_started | modules_scheduled | free_modules`) and
publishes `billing.subscription.updated` (reason `modules_changed`, `modules_upgraded`, …). `POST /v1/billing/quote`
(read roles) prices a selection for the workspace and previews the change (`purchase | scheduled | immediate | upgrade |
none`, the prorated charge, `remove_at`, the renewal price) without changing anything.

#### 3.11.3 The card rail (Stripe, `stripe_modules.go`)

A purchase is a subscription checkout priced at the total with metadata `owletly_plan=modules`, `owletly_modules`,
`owletly_switch_off`; the verified subscription's modules become the items. A running card subscription is **updated in
place** through the new payment port method `payment.SubscriptionUpdater.UpdateSubscription` (never a second checkout):
any module added → `proration_behavior=always_invoice` with `payment_behavior=error_if_incomplete` (Stripe charges or
credits the difference at once; a declined card changes nothing, 422 `payment_declined`), removals only →
`proration_behavior=none` (the price drops from the next period; the modules stay `removing` until it starts). Mirroring
follows `owletly_modules` and `owletly_change` (`immediate | period_end`): an immediate update ends at once only the
modules removed BY it (Stripe credited them); a module already `removing` from an earlier period-end change (never
credited) keeps its access until its `remove_at` (money review 2026-12-08). The update's idempotency key names the
request (`modules-<16 hex of its parameters>` at the subscription's row version) and a refused update (a declined card)
moves the row version on (audit `billing.subscription.modules_refused`): Stripe replays a stored decline under its key for
24 h, so the retry after fixing the card, or another selection, must not reuse it. The Bangladesh card contingency sells modules
the same way (§3.10; until 2026-12-11 it sold plans only, 422 `modules_not_on_card_contingency`): the purchase is a contingency
checkout carrying `owletly_modules` and the contingency marker, adoption moves the workspace to the card rail with exactly those
modules (items re-priced in the card currency when adopted from BDT), and later changes are the in-place updates above, taxed as the
contingency's export and refused 503 `card_contingency_off` while the contingency is not offered. A ladder plan on a card moves to
modules at once (Stripe prorates).

#### 3.11.4 Entitlements (fail-safe)

`Entitlements` of a modular workspace = its `active` and `removing` items resolved through the catalogue (+ core modules +
free modules not switched off); a code the catalogue no longer knows keeps the platform module of the same id; limits are
summed. Every other plan: the plan's modules less free modules switched off. With flag `billing.enforce_entitlements` on,
each change makes the governed modules (those of any catalogue module or plan, with their `DependsOn` closure) the
enabled ones; platform-tier and protected modules, and modules billing does not govern, are never touched. With the flag
off only the owner's free-module switch is applied (owlEDU on or off). An unpaid status never disables modules
(suspension is the `tenant_suspended` path).

#### 3.11.5 Pilot, alpha and migration

* **Alpha** (A-27): the admin-only `alpha` plan (every module, never invoiced) is unchanged.
* **Pilot** (Q-7): `billing.enrol_pilot {modules?, months?, reason}` sets `pilot_until`; periods starting before it get
  `catalog.pilot`: **free while `charging` is off** (interim reading of CF-24: no live Bangladeshi rail, tax invoices or
  legal pages yet), then `discount_bps` off (proposal 50 % for 6 months). `billing.end_pilot` ends the terms.
* **The ladder** (`closer`, `shield`, `books_stock`, `growth`, `scale`; `legacy: true`) is never on the configurator or
  the pricing page, and is sold on the old plan endpoints only while `catalog.offer_legacy_plans` is on (default on until
  the founders approve the prices). Workspaces on it keep it; `billing.migrate_to_modules {tenant_id?, dry_run}` moves
  paying Bangladeshi workspaces to the same modules (each catalogue module whose platform modules the plan includes)
  **from their next renewal**, with a notice of the new price; card subscriptions are listed for the owner to move;
  trials and free workspaces choose modules themselves. `billing.set_modules {modules, switch_off?, reason}` puts a
  workspace on modules now without payment (support, comp). `billing.set_plan` refuses the modular plan.

#### 3.11.6 Public catalogue and quote (the site's pricing page)

`GET /public/v1/billing/catalog?country=&currency=` and `GET|POST /public/v1/billing/quote` (`modules`, `switch_off`,
`country`, `currency`, `interval`, `consumer`): no credentials, rate limited per IP and kill-switched by the platform,
`Cache-Control: public, max-age=300`. The country picks the rail and billing currency (country lock: Bangladesh is
quoted in BDT only, 422 `currency_not_offered` otherwise; AU in AUD; elsewhere USD); the tax assumes a business customer
unless `consumer=true` (a held consumer abroad is flagged `tax.held`). Both carry `status: proposal` until the founders
approve the prices.

#### 3.11.7 Console (apps/console, 2026-12-08)

- **`/billing/modules` (the configurator, P2b / P2c):** modules grouped by suite with their tax-inclusive price in the
  workspace's currency, bundles to start from, monthly or yearly (fixed until renewal: 422 `interval_change_at_renewal`
  in words), what a module needs added with it (and what needs it removed with it), owlEDU shown as **free and
  optional** (a switch, never charged). The summary side asks `POST /quote` and says **what changes when**: an upgrade
  starts now and charges the prorated difference to the period end (the amount shown before paying, then the wallet's
  or Stripe's page); a removal keeps working until the period end and is not refunded; a ladder plan's change waits
  for its renewal. A ladder workspace (no items) starts from the catalogue modules its plan's entitlements already
  give, so "Move to modules" never silently drops what it has. Owner only (accountants and admins look); the alpha's
  managed plan shows prices but no changes (409 `plan_managed_by_owletly`). One idempotency key per selection. Every
  amount states its tax from the quote's own `tax` (review 2, `lib/modules.ts` `taxAside` / `catalogTaxLine`): "tax
  included" only when the amount carries tax, the zero-rated label ("GST-free export") at a 0 % rate, "no tax charged"
  when the issuer is not tax-registered or the regime is unconfigured (`not_registered` / `unconfigured`, no code), and
  "VAT 15% is added to every price" on a tax-exclusive list; the summary, "what changes when", the pay button and the
  phone total bar all use it.
- **`/billing`:** the modules with what ends when (`removing` → "Ends …", `scheduled` → "Starts next period"),
  "Refunds" (money paid twice: refunded to the paying wallet or card unless the owner asked in writing for a credit)
  and the checkout return `?result=duplicate` in words. `/billing/plans` keeps the ladder only for workspaces on it
  (403 `plan_not_offered`, 422 `choose_modules` in words).
- **Entitlements in the nav (§3.11.4):** a module `/me` reports switched off carries a lock in the sidebar and its pages
  show what it unlocks with "Add to my plan" (`/billing/modules?add=<code>`, owner) or "ask the owner" (other roles);
  billing itself is never locked (`shell/locked.ts`, `shell/ModuleLocked.tsx`). The locked page's price names the
  modules the configurator adds with it (its `requires`, transitively, minus what the workspace keeps) and their price
  together, and promises no start date: a purchase, a prorated upgrade or a change at renewal is the configurator's
  "what changes when" (review 2).

Tests: `apps/console/src/modules/billing/lib/modules.test.ts`, `pages/modules.test.tsx`, `shell/locked.test.tsx`.

#### 3.11.8 Usage of the limits: counted, warned about, never enforced yet (P2-14, D-1059; 2026-12-11)

The limits the plans and modules publish (`Entitlements.Limits`: `seats`, `orders_per_month`, `ai_conversations`,
`shield_checks`; absent = unlimited) are **counted by the module that owns the data** and only **warned about** — the
founders' P2-14 recommendation "warn first, enforce with the first paid plans". Billing never reads another schema: each
counting module implements `contracts.UsageCounter` (`CountUsage(ctx, tenantID, key, from, to) (n, ok, err)`) as an optional
extension of the port it already provides, asserted at call time.

| Key | Counted by | What counts | Period |
|---|---|---|---|
| `seats` | identity (`contracts.Workspace`) | memberships not disabled (owners included; a pending invitation is not a seat) | now |
| `orders_per_month` | sales (`contracts.Orders`) | orders that left draft (`confirmed_at`), imported channel orders included | month |
| `shield_checks` | shield (`contracts.Risk`) | risk assessments, re-assessments included, the demo seed's excluded | month |
| `ai_conversations` | closer (`contracts.Messenger`) | conversations with at least one AI message | month |

The month is the calendar month in the workspace's time zone. `GET /v1/billing/usage` (read roles) →
`{plan, period_start, period_end, timezone, warn_percent, enforced: false, items[{key, label, period, used, limit?, percent,
state}]}` with `state` `ok` | `near` (at or above `usage.warn_percent`, default 80) | `over` | `unlimited` | `unknown` (the counting
module is not running or its count failed: never a guess). Job **`billing.usage_check`** (hourly) gives the owner one billing
notice per limit, level and month — `usage_near` (info) and `usage_over` (warning), "nothing is blocked" — audited
`billing.usage.near` / `billing.usage.over`; setting `usage.notify` off stops the notices (the counts are still shown). Nothing is
refused: when enforcement comes with the paid plans, the counting modules refuse at their own boundary, asking billing for the
limit (`port.Usage` is the extension for them and ops). Tests: `usage_integration_test.go` (fakes: states, the month, notices
once, a failing counter), `modules/all/usage_integration_test.go` (the real counters on the real schemas).

### 3.12 Money paid twice is refunded (P2-09 option 1, D-1060; BUG-0571)

* **A second subscription checkout** no longer replaces the first. The open checkout of the same selection and amount
  is **reused** while Stripe still shows it open (`subscriptions.checkout_session_id | checkout_url |
  checkout_expires_at | checkout_amount_minor`). If two complete anyway, a second live subscription that does not declare
  `owletly_replaces` = the current one is a **duplicate**: the first stays, the duplicate is cancelled at once and its
  first payment refunded to the card (outcome `duplicate`, `?result=duplicate` on the return, audit
  `billing.subscription.duplicate_cancelled`; a trial charged nothing and is only cancelled).
* **A wallet capture on a closed invoice** (paid by bKash and by Nagad) is recorded as before (`payment_unapplied`) and now
  owed back.
* Owed money is a row of **`billing.payment_refunds`** (one per captured payment, deduplicated), with an owner notice
  `refund_due` and job `billing.refund`, which refunds on the provider that took the money (bKash, Stripe) by the provider's
  own payment id (`provider_payment_id`, migration `0032_refund_payment_id.sql`: bKash refunds by its paymentID, while
  `payment_ref` — the deduplication key — is its trxID; refunding by the trxID always failed); **Nagad has no
  refund API** → `manual_required`; above `refunds.max_auto_minor` per currency (Tk 50,000, US$500, A$750) or with flag
  `billing.auto_refund` off → `manual_required`. A refunded duplicate card payment also gets a credit note on its mirrored
  invoice (it was revenue); a capture on a closed invoice never was.
* Operators: `billing.list_refunds {status?}` and `billing.resolve_refund {refund_id, resolution: retry | refunded
  (reference) | credit (written_request_ref)}` — **a credit instead of a refund needs the merchant's written request**
  (P2-09). The owner reads `GET /v1/billing/refunds`.

### 3.13 Month-end rates for the AUD total (P2-08, D-1095: "an AUD total with automated management with HITL")

* Job `billing.fx_fetch` (every 6 hours; setting `fx.auto_fetch`) reads the **published** rates: the Reserve Bank of
  Australia's F11.1 table (A$1 = USD, 4 pm Sydney; `fx.rba_url`) and Bangladesh Bank's FX rate sheet (USD/BDT weighted
  average rate; `fx.bangladesh_bank_url`), and keeps one **proposal** per pair for the current month (months in the
  Lumetrix issuer's time zone): `AUD→USD`, `USD→BDT` and the cross `AUD→BDT`, each with the published figures it came from
  (`source_detail`). The proposal standing when the month ends is the month-end rate; in the first days of a month the
  previous month is refreshed too. A publication more than a week before the month is refused (stale). In simulator
  integration mode the source is a simulator with fixed rates (no network).
* **Nothing reaches the report before a person approves it after the month has ended**:
  `billing.review_fx_rates {month, decision: approve | reject, note}` (422 `month_not_ended` before; approved rates enter
  `billing.fx_rates` dated as published, audited with the reviewer; `billing.set_fx_rate` stays for corrections).
* `billing.close_month {month, note}` (dangerous) freezes the month into `billing.revenue_months` (reporting currency,
  the AUD total with its per-holder and per-account breakdown, the rates used): refused while the month runs, while a
  proposal waits (`rates_not_reviewed`), while a currency has no approved rate (`rates_missing`), while a rate it would
  use is dated before the month and was not approved for it (`rates_stale`: the report falls back to older rates, so a month whose fetch failed or
  whose proposals were rejected would otherwise close at last month's rates with nobody approving one; approve the
  month's proposals or enter its rate with `billing.set_fx_rate`) or when the report does not reconcile; a closed month's
  rates never change (`month_closed`).
* The revenue report (`GET /ops/v1/billing/revenue`) defaults to AUD: `total` and `total.by_holder` / `by_account` are the
  converted figures.

## 4. Data (schema `billing`)

| Table | Notes |
|---|---|
| `subscriptions` | one per tenant (`UNIQUE (tenant_id)`): plan, pending plan, rail, collection, status, currency, amount, interval, period, trial end, cancel flag, provider customer / subscription ids, checkout ref, `past_due_since`, `grace_until` (ops extension), `suspended_at`, `suspended_by_billing`, `version` (optimistic concurrency) |
| `invoices` | number (unique), kind, plan, period, lines (jsonb), amount + currency, status, issued / due / paid / voided, legal issuer (jsonb), provider, provider invoice id (unique per provider), current attempt + attempts + provider page URL / expiry, payment ref |
| `dunning_events` | what the sweep did; `UNIQUE (tenant_id, dedupe_key)` makes every step happen once |
| `notifications` | owner notices for the console (recipients = owner user ids from `contracts.Workspace.Owners`; no email infrastructure yet) |
| `webhook_events` | verified provider events processed; `UNIQUE (provider, event_id)` (dedupe across tenants) |
| `invoice_sequences` | `(prefix, year) → last_value`; platform-level counter, **no tenant_id and no RLS** (it holds no tenant data); also the credit-note sequences (`…-CN`) |
| `invoices` (0003 columns) | `net_minor` (NULL = legacy), `tax_minor`, `tax_status` (legacy \| computed \| not_registered \| unconfigured \| provider), `tax_regime`, `tax_country`, `customer_country`, `tax_code`, `tax_rate_bps`, `tax_inclusive`, `tax` (snapshot jsonb), `vds_withheld_minor`, `vds_status`, `vds_certificate`, `vds_certificate_date`; CHECKs: net + tax = amount, withheld ≤ tax, received ⇒ certificate |
| `credit_notes` | refunds: number (unique), invoice, rail, currency, amount = net + tax, reason, reference (unique per invoice), refunded_at, tax effect jsonb, created_by; tenant table, forced RLS |
| `tax_profiles` | one per tenant: legal name, address, tax id, business status, withholding entity, Australian establishment, declared / operator-reviewed at, note |
| `fx_rates` | platform FX table (`from`, `to`, `rate numeric(18,8)`, `as_of`, `source`, `note`, `created_by`); `UNIQUE (from, to, as_of)`; platform-level, no tenant data, no RLS |
| `provider_tax_rates` | `(provider, mode, key) → provider_id` (Stripe `txr_…`); platform-level, no tenant data, no RLS |
| `subscriptions.contingency` (0004, 2026-12-03) | `'bd_card'` for a Bangladeshi workspace on the card rail through the contingency (§3.10), else NULL; partial index for ops' count |
| `subscription_items` (0006, 2026-12-07) | the modules of a modular subscription: code, status (`active`, `removing` + `remove_at`, `scheduled`), list price per interval when added, currency, source (checkout, upgrade, migration, operator, provider); `UNIQUE (tenant_id, code)`; tenant table, forced RLS |
| `subscriptions` (0006) | `opted_out text[]` (free modules switched off), `pilot_until`, `checkout_session_id`, `checkout_url`, `checkout_expires_at`, `checkout_amount_minor` (the open checkout reused, BUG-0571) |
| `invoices.kind` (0006) | + `upgrade` (prorated charge of added modules) |
| `payment_refunds` (0006) | money owed back (§3.12): reason, provider, payment reference (unique per tenant and provider), amount, status (pending, refunded, manual_required, credit_requested, failed), provider refund id, written request reference; tenant table, forced RLS. **0032 (2026-12-08):** `provider_payment_id` — the provider's id of the payment to refund when it differs from the reference (bKash paymentID vs trxID); NULL = refund by `payment_ref` |
| `fx_proposals` (0006) | month-end rates proposed for review (§3.13): month, pair, rate, as_of, source and source detail, status, reviewer; platform-level, no tenant data, no RLS |
| `revenue_months` (0006) | closed months: reporting currency, totals per holder and account, rates used, who closed it; platform aggregates, no RLS |
| `invoices` (0005, 2026-12-03) | `action_required_at` (NULL = not waiting), `action_url` (the provider's hosted invoice page, CHECK absolute http(s), ≤ 2000 chars) — cleared by every write of a non-open invoice; `dunning_events.kind` adds `action_required` (BUG-0567) |

Every tenant table has `tenant_id` and forced RLS. Subscription transitions run in **one platform transaction**
(`InPlatformTx`) because they commit together with `platform.tenants` (plan label, suspended / active) and
`platform.tenant_modules`; every billing statement still filters on `tenant_id`. Reads and invoice-attempt writes
use tenant transactions. The only cross-tenant reads are the sweep's candidate scan (ids only) and the ops-facing
health statistics.

## 5. API

Tenant (`/v1/billing`, read = `billing.read` + owner / admin / accountant, manage = `billing.manage` + owner):

| Method | Path | |
|---|---|---|
| GET | `/subscription` | summary + rail, collection, issuer, next invoice, open invoice, **banner** (`state`, severity, message, pay URL, due / suspend dates), entitlements, notices, `provider_mode` (TEST badge). Starts the trial when the workspace has no subscription. |
| GET | `/plans` | catalog priced in the billing currency (`current`, `pending`, `placeholder`) |
| POST | `/subscription/checkout` `{plan_code, provider?}` | → `{subscription, invoice?, next_action, scheduled}` (bKash / Nagad pay page — `provider` is the payer's choice, §3.9 — / Stripe Checkout URL, or a scheduled change) |
| POST | `/subscription/change-plan` `{plan_code, provider?}` | same rules (§3.2, §6.2) |
| POST | `/subscription/cancel` · `/subscription/resume` | at period end · undo (Stripe: portal) |
| POST | `/portal` | Stripe customer portal URL (422 `portal_not_available` on the bKash rail) |
| GET | `/invoices` · `/invoices/{id}` | paged, newest first; open invoices carry `pay_url` |
| POST | `/invoices/{id}/pay` `{provider?}` (or `?provider=`) | → `{invoice, next_action}` (Bangladesh: bkash or nagad, §3.9; Stripe-collected invoices: the portal) |
| GET | `/notifications[?all=true]` · POST `/notifications/{id}/dismiss` | owner notices |
| GET | `/dunning` | dunning record |
| GET | `/tax-profile` | buyer details and declarations + `id_label`, `asks`, `missing`, `notes` (UI copy) for the workspace's market |
| PUT | `/tax-profile` | (owner) merge buyer details / declarations; audited; a declaration change clears an operator review |
| POST | `/invoices/{id}/vds-certificate` `{certificate_number, certificate_date}` | (owner) record the Mushak-6.6 certificate (422 `vds_not_applicable`) |
| GET | `/catalog` | (read roles) the module catalogue in the workspace's currency with its tax label and the workspace's modules (`current`, item `status`; on a ladder plan or trial, `current` = the plan entitles every platform module the catalogue module switches on), switched-off free modules, pilot (0.3) |
| POST | `/quote` `{modules, switch_off?, interval?, provider?}` | (read roles) the selection priced with this workspace's tax and a preview of the change (§3.11.2); `provider: "stripe"` while the card contingency is offered → the card quote (USD, the international issuer, the export tax; §3.10) |
| POST | `/subscription/modules` `{modules, switch_off?, interval?, provider?, tax_profile?}` | (owner) choose the modules (§3.11.2) → `{subscription, quote, change, invoice?, next_action}` |
| GET | `/refunds` | (read roles) refunds Owletly owes or made to this workspace (§3.12) |
| GET | `/usage` | (read roles) each limit's use this month (seats now), its limit and state; warned about, never enforced (§3.11.8) |

The checkout / change-plan body accepts an optional `tax_profile` (saved first). Invoice responses carry `net_minor`, `tax_minor`,
`tax_status`, `tax`, `vds_*`, `amount_due_minor`, `refunded_minor` (and `credit_notes` on the detail read); plans carry
`tax_inclusive` and `tax_label`; the subscription view carries `collection_notice` and `tax_profile_missing`. Since 2026-12-02
invoices carry `account` (settlement account) and `pay_urls`, credit notes `account`, the subscription view `pay_providers`. Since 2026-12-03
the subscription view carries `card_contingency` and plans carry `card` (Bangladesh card contingency, §3.10; absent while it is off); checkout and
change-plan accept `provider: "stripe"` (or `"card"`) for it; new problem 503 `card_contingency_off`.

Public (`/public/v1/billing`, no auth, rate limited): `GET /catalog`, `GET|POST /quote` (the pricing page, §3.11.6), `GET /pay/{token}[?provider=bkash|nagad]` (→ 303 provider page, or the console
`?result=paid|closed`), `GET /return/{token}` (the provider sends the payer back — bKash `?paymentID=&status=`, Nagad
`?payment_ref_id=&status=`; **pull-to-verify** on the provider the token names, then 303 to
`console_billing_url?result=paid|active|pending|failed|cancelled|unapplied&invoice=`).

Hooks (`/hooks/billing`): `POST /stripe` (Stripe-Signature, billing's own endpoint secret), `GET|POST /bkash?t=<return
token>&paymentID=&status=` (unsigned hint → pull), `GET|POST /nagad?t=<return token>&payment_ref_id=&status=` (Nagad's unsigned
callback → pull on Nagad, D-057; 2026-12-02), `POST /simulator` (payment simulators; simulator mode only; only the instance names
`simulator`, `bkash`, `nagad`, `stripe`).

## 6. Ports and integrations

### 6.1 Bangladesh rail (owletly_managed): bKash or Nagad

Nagad (2026-12-02, §3.9): `CreatePayment` on the team's Nagad merchant account (`credentials.nagad.*`); no execute step, the
callback (`?payment_ref_id=&status=`) is only a hint — the payment is verified by a pull; no refund API (refunds in the Nagad
merchant panel, recorded as credit notes). Everything below about verification, amount checks and unapplied money applies to
both wallets; each callback and event is verified on the provider that opened the attempt.

`CreatePayment` on the team's bKash merchant account (`credentials.bkash.*`, purpose `invoice`, reference = invoice
id, return / callback URL = the signed return link). bKash's callback is unsigned: the attempt is pulled
(`Retrieve`), an approved one is executed (`Capture`, `ConfirmRequired`) — on the callback's `status=success` hint
too, because bKash's query reports an approved payment as `Initiated` (open) until it is executed; a refused execute
falls back to the pulled state — and the invoice is paid only when the captured amount and currency equal the
invoice (else a `payment_failed` record with `amount_mismatch`). Money captured for an invoice that was closed
meanwhile (voided by a plan change, paid by a concurrent attempt or by the other wallet) is never dropped: a callback or
event naming another attempt of a paid / void invoice is pulled (never executed) and, when captured, recorded on the voided
invoice (`payment_ref`), audited (`billing.payment.unapplied`, with its account) and shown to the owner (`payment_unapplied`
notice). Before 2026-12-02 a closed invoice short-circuited verification, so such a capture was dropped. The
provider is never called inside a database transaction (the simulator delivers webhooks synchronously into the
server).

### 6.2 Stripe rail (provider_managed)

(0.2) Every subscription checkout carries the decision's Stripe **tax rate** and every mirrored invoice its tax (§3.5).

* `CreateCustomer` once per workspace on the team's account (receipts to the oldest owner's email), then
  `CreateSubscriptionCheckout` (mode=subscription, inline `price_data`, `trial_period_days` = the rest of the Owletly
  trial, metadata `owletly_tenant`, `owletly_plan`; success URL carries `{CHECKOUT_SESSION_ID}`).
* State is **mirrored from verified webhooks**: the event only routes; the subscription is pulled
  (`RetrieveSubscription`) and copied (status, plan from `owletly_plan`, price, period, cancel flag). A subscription of
  another customer, a Connect event (`account` set) or another owner's event is ignored. `invoice.paid` /
  `invoice.payment_failed` are mirrored as Owletly invoices; a failure starts the same grace / suspension clock as the
  bKash rail (Stripe sends its own reminders).
* **Renewals waiting for 3-D Secure (§6.2.1)**: `invoice.payment_action_required` is handled since 2026-12-03.
* **Modules** (0.3): bought by checkout and changed **in place** with `payment.SubscriptionUpdater` (§3.11.3); a second
  checkout of the same selection reuses the open session and a duplicate subscription is cancelled and refunded (§3.12).
* **Change plan** (ladder plans): a workspace with a Stripe subscription gets a
  new checkout for the new plan whose trial runs to the end of the paid period; when the new subscription is
  verified it becomes current and the old one is cancelled (immediately, no refund — the old period was paid in
  full). Requested from the payments owner: `UpdateSubscription` (price change with `proration_behavior`), after
  which Stripe prorates as ADR-0021 intends. **Resume** goes through the customer portal for the same reason
  (no "un-cancel" in the port).

#### 6.2.1 Renewals that wait for the customer (`invoice.payment_action_required`, BUG-0567, 2026-12-03)

An off-session renewal whose card issuer asks for authentication (3-D Secure) is not a declined card: Stripe puts the
PaymentIntent in `requires_action` and sends `invoice.payment_action_required` together with `invoice.payment_failed`
(research [`stripe-bd-cardholders.md`](../integrations/stripe-bd-cardholders.md) §5). More likely for Bangladeshi cards on the
dormant card contingency rail (§3.10), but handled for every Stripe-rail workspace.

| Step | Behaviour |
|---|---|
| Verify | `POST /hooks/billing/stripe`: signature verified before parsing (as every event); duplicates by event id |
| Pull (D-057) | `payment.InvoiceRetriever.RetrieveInvoice` (`GET /v1/invoices/{id}?expand[]=payment_intent`): only the **pulled** invoice's status, customer and `hosted_invoice_url` are used — the event's own copy only if Stripe no longer knows the invoice. Pulled `paid` / no longer `requires_action` → outcome `not_waiting`, nothing shown; another customer's invoice → ignored |
| Link check | absolute `https` (http only from the simulator), no credentials, ≤ 2000 chars; live Stripe: host `stripe.com` / `*.stripe.com`; otherwise refused (logged, ignored) |
| Record | the mirrored `provider` invoice (issued now if `payment_failed` has not arrived yet) gets `action_required_at` + `action_url`; dunning event `action_required`; audit `billing.invoice.action_required` |
| Tell the owner | notice `payment_action_required` (once per invoice) with the link — "a security check (3-D Secure), not a declined card"; the `payment_failed` notice says the same instead of "update your card"; the **banner** keeps its state (`past_due` / `grace` / `suspended`, or `invoice_due` if the failure has not arrived) with a confirm message, `action_url` and `pay_url` = the link; `POST /v1/billing/invoices/{id}/pay` redirects to the link instead of the card portal; `open_invoice` / invoices carry `action_required`, `action_url` |
| Reminders | Stripe cannot finish an off-session retry without the cardholder, so for a provider-managed subscription with such an invoice Owletly sends its reminders on `dunning_schedule_days` (day 0 is the notice itself) with the link; the final notice and the suspension notice carry it too (provider-managed reminders without a waiting invoice now say "update your card in the billing portal" instead of an empty bKash link) |
| Clock | unchanged: `invoice.payment_failed` starts past_due → grace → suspension as before |
| Confirmed | Stripe sends `invoice.paid`: the invoice is paid, the action fields are cleared, dunning ends |
| Simulator | `payment.RenewActionRequired` (`Renew(…, "action_required")`): the action and failed events with a TEST page of kind `invoice`; approving it (`ConfirmInvoice`) pays the invoice |

Tests: `TestRenewalNeedingAuthenticationThroughTheSimulator`, `TestStripeActionRequiredIsPulledBeforeTheLinkIsShown` (fake Stripe:
forged event, pulled link wins over the event's, replay, `not_waiting`, paid clears, other customer ignored),
`TestValidActionURL`, `TestBannerForARenewalWaitingForConfirmation`; adapter `TestStripeRetrieveInvoice`, webhook mapping.

## 7. Events

| Type | When | Payload (no PII) |
|---|---|---|
| `billing.subscription.started` | trial created; a paid plan starts | `SubscriptionEvent`: `subscription_id, plan, previous_plan, pending_plan, status, previous_status, rail, collection, currency, amount_minor, interval, current_period_end, trial_end, cancel_at_period_end, past_due_since, reason` |
| `billing.subscription.updated` | plan scheduled / changed, renewal, trial extended, grace, mirror | same |
| `billing.subscription.past_due` | an invoice is overdue / a card payment failed | same |
| `billing.subscription.suspended` | grace ended (flag on) | same (`reason: nonpayment`) |
| `billing.subscription.reactivated` | a payment / ops lifted a billing suspension | same |
| `billing.subscription.cancelled` | the paid plan ended (cancellation, Stripe deletion) | same |
| `billing.invoice.issued` / `.paid` / `.voided` | invoice lifecycle | `InvoiceEvent`: `invoice_id, subscription_id, number, kind, plan, rail, status, currency, amount_minor, period_start, period_end, due_at, paid_at, reason` |
| `billing.payment.failed` | a provider attempt failed / mismatched / a Stripe invoice failed | `invoice_id, subscription_id, rail, provider, failure_code, currency, amount_minor` |
| `billing.credit_note.issued` | a refund was recorded | `credit_note_id, invoice_id, number, invoice_number, rail, currency, amount_minor, tax_minor, off_platform` |

Since 0.2 `InvoiceEvent` also carries `net_minor, tax_minor, tax_status, tax_regime, tax_code, tax_rate_bps, vat_withheld_minor`.

The section for billing in `kb/architecture/event-catalog.md` is pending (that file is not owned by billing).

## 8. Settings, flags and actions

Settings are **global only**: billing always reads `defaults ⊕ global` (a tenant override is ignored).
`plans`, `free_plan`, `trial_plan`, `trial_days_default` (14), `trial_end_action` (`downgrade_to_free`),
`trial_reminder_days` (3), `dunning_schedule_days` ([0, 3, 7]), `grace_days` (7), `payment_terms_days` (0),
`checkout_invoice_ttl_days` (7), `invoice_prefixes` ({bkash: OWL-BD, stripe: OWL-INT}), `issuer_bd` /
`issuer_intl` ({name, address, tax_id, timezone}), `public_api_base_url` and `console_billing_url` (operator only),
`credentials.bkash.{app_key, app_secret, username, password}` (writeOnly, masked by ops) and `.base_url`,
`stripe.{secret_key, webhook_secret}` (writeOnly) and `stripe.{api_version, base_url}`, `mode` (test | live).
0.2: `issuer_*.{country, registration_id, tax_registered, account_label, fiscal_year_start_month}` (`issuer_bd.country` is
schema-locked to BD; `issuer_intl.country` can never be BD), `tax.price_basis` (per currency inclusive | exclusive), `tax.rules.{BD,AU}`
(codes per issuer country — only that regime's codes —, export conditions, `hold_foreign_consumers`, `withholding_at_source`,
`credit_note_recipient_threshold_minor`, `decision_required`, `verified_by_adviser`, `note`), `reporting.currency` (USD),
`bkash.{collection_mode, max_payment_minor, refund_window_days, max_partial_refunds, source_note, verified_by_adviser}`.
2026-12-03 (§3.10): flag `billing.bd_card_contingency` (off; global or per workspace); settings `bd_card_contingency_counsel_cleared` (false;
required for live use, set with a reason) and `bd_card_contingency_currency` (`USD` | `BDT`, default USD).
2026-12-07 (0.3): `catalog` (§3.11: `status`, `approved_by`, `approved_on`, `note`, `annual_months`, `offer_legacy_plans`, `modules[]`
{code, name, name_bn, description, description_bn, suite, kind, modules, requires, prices, limits, availability}, `bundles[]`,
`pilot` {charging, discount_bps, months, note}), plans' `modular` / `legacy`, `refunds.max_auto_minor` (§3.12), `fx` {auto_fetch,
source published | simulator, rba_url, bangladesh_bank_url} (§3.13); defaults changed: `tax.rules.BD.domestic_code` VAT5,
`tax.price_basis.USD` inclusive, `reporting.currency` AUD. Flag `billing.auto_refund` (on).
2026-12-11: `usage` {warn_percent (80), notify (true)} (§3.11.8).
2026-12-02: `credentials.nagad.{merchant_id, merchant_number, merchant_private_key, pg_public_key}` (writeOnly, masked) and
`.base_url` (operator only), `nagad.{max_payment_minor, refund_window_days, source_note, verified_by_adviser}`; flags
`billing.provider.bkash.enabled` / `billing.provider.nagad.enabled` (on). Health shows `bkash_configured`, `nagad_configured` and
`bd_pay_providers` and is degraded (outside simulator mode) only when **neither** Bangladeshi wallet is configured.

Actions (all audited by the platform; tenant-scoped ones take `tenant_id` from the action call):

| Action | Notes |
|---|---|
| `billing.set_plan {plan_code, reason?}` | comp / migration: the plan starts now without payment. 409 while unpaid or for a Stripe-managed subscription (change it in Stripe, then sync). |
| `billing.extend_trial {days}` | only a Owletly trial (not a Stripe one) |
| `billing.mark_invoice_paid {invoice_id, reference, account?}` | **dangerous**; manual reconciliation (`payment_ref = manual:<reference>`), applied like a payment; `account` = the settlement account the money was checked in (Bangladesh: bkash or nagad; default the invoice's) |
| `billing.void_invoice {invoice_id, reason}` | **dangerous**; voiding the unpaid renewal forgives it: dunning ends, a billing suspension is lifted |
| `billing.run_dunning {as_of?, tenant_id?}` | global; runs the sweep now and returns a report; `tenant_id` restricts it to one workspace (always pass it with a dev `as_of` on a shared stack: without it every workspace is renewed, dunned and suspended as of that time); `as_of` refused in production |
| `billing.sync_from_stripe` | pull + mirror the Stripe subscription |
| `billing.reactivate_tenant {days?, reason?}` | lifts a billing suspension without payment: status `grace` with `grace_until = now + days` (default grace_days) |
| `billing.set_fx_rate {from_currency, to_currency, rate, as_of, source, note?}` | global; records / corrects a dated FX rate (audited with before / after) |
| `billing.list_fx_rates {currency?, limit?}` | global; the FX table, newest first |
| `billing.record_refund {invoice_id, amount_minor, reference, reason, off_platform?}` | **dangerous**; records a refund as a credit note (§3.6) |
| `billing.record_vds_certificate {invoice_id, certificate_number, certificate_date}` | records a Mushak-6.6 certificate (§3.5) |
| `billing.review_tax_profile {note, clear?}` | records an operator's review of the workspace's tax declarations (consumer abroad; export evidence) |
| `billing.set_modules {modules, switch_off?, reason}` | (0.3) the modular plan with these modules now, without payment (support, comp); refused while unpaid or for a running card subscription |
| `billing.enrol_pilot {modules?, months?, reason}` / `billing.end_pilot {reason}` | the real-merchant pilot terms (§3.11.5) |
| `billing.migrate_to_modules {tenant_id?, dry_run?}` | global; ladder plans → the same modules from the next renewal (§3.11.5) |
| `billing.list_refunds {status?, limit?}` / `billing.resolve_refund {refund_id, resolution, reference?, written_request_ref?}` | global / **dangerous**; refunds owed (§3.12) |
| `billing.fetch_fx_rates {month?}` · `billing.list_fx_proposals {month?}` · `billing.review_fx_rates {month, decision, note?}` · `billing.close_month {month, note?}` (**dangerous**) · `billing.list_revenue_months` | global; month-end rates and closing (§3.13) |

## 9. Operations (runbook)

* **Health**: database, `contracts.Workspace`, valid settings, provider configuration (degraded in live integration
  mode without Stripe / bKash credentials), subscription counts per status, **MRR per currency** (active + dunning
  subscriptions; yearly prices / 12), last sweep report, `tax_setup_warnings` (missing BIN / ABN, rules awaiting a decision
  or an adviser; informational, never degrades).
* Tax, refunds, VDS certificates, the FX table and the revenue report: [runbook](../../runbooks/payments.md) §10.1–10.3.
* **A merchant paid but billing did not notice** (lost webhook): `billing.sync_from_stripe` (card) or open the
  invoice's pay link (bKash: the open attempt is pulled and executed); for money received outside the rail,
  `billing.mark_invoice_paid` with the transaction reference.
* **A merchant needs time**: `billing.reactivate_tenant` (lifted now, `days` more before a new suspension) or
  `billing.extend_trial`.
* **Stop suspensions platform-wide**: flag `billing.suspend_on_nonpayment` off (dunning stops at grace).
* **"You are close to / went over a plan limit"** (§3.11.8): nothing is blocked — limits are counted and warned about only.
  `GET /v1/billing/usage` (as the workspace) shows the counts; a count `unknown` means the counting module is not running.
  Stop the notices platform-wide with setting `usage.notify` false; move the warning line with `usage.warn_percent`.
* **Kill switch**: the module kill switch stops checkout, payments, the sweep (paused, not dead-lettered) and the
  public pay link; verified webhooks keep their dedupe record and are retried by the provider.

## 10. Security and privacy

* No card data: card entry is Stripe-hosted only (SAQ A); requests carry ids, amounts and metadata.
* Webhooks are verified before parsing; forged, tampered, unsigned and expired bodies are 401 and change nothing;
  replays are acknowledged as duplicates. Unsigned bKash hints and client redirects are never trusted: the attempt is
  pulled, its reference and tenant checked, amount and currency matched (D-057).
* Public links are HMAC-signed with a key derived from `OWLETLY_LINK_SECRET` (label `owletly/billing/link/v1`), carry the
  tenant (needed under forced RLS) and expire (pay links 120 days after the due date, return links 7 days).
* **Suspended workspaces can still pay.** The platform guard returns 403 `tenant_suspended` on every `/v1` route
  (billing included) and identity refuses sessions for suspended workspaces, so the public pay link deliberately
  skips the tenant-status check (kill switches still apply). Every dunning notice and the banner carry it.
* **Roles.** The platform RBAC map grants every `*.read` key to every role and every key to admin; billing narrows
  `billing.read` to owner / admin / accountant and `billing.manage` to the owner with an extra role gate in its
  router (requested from platform: express both in `rbac`).
* Events carry no PII; notifications store owner user ids, not emails; credentials are never logged
  (`payment.Credentials` masks itself) and ops shows them masked.
* Tax profiles hold the buyer's legal name, address and tax id (business data; for a consumer, personal data): tenant table under
  forced RLS, edited by the owner only, copied onto the invoices they appear on (tax evidence), never put in events. The revenue and
  tax reports are cross-tenant aggregates for platform administrators only (`ops.billing.read`); `Revenue` / `TaxSummary` do no
  authorisation themselves — callers must (contract comment).

## 11. Testing

`services/core/internal/modules/billing/*_test.go` (unit + DB integration through testkit; `contracts.Workspace` is a
fake that embeds the interface, the payment simulators deliver webhooks into the router in-process):
rail selection per pack and collection per capability; gapless numbering per rail (including a rolled-back issue
and a superseded invoice); the dunning state machine with a fixed clock (day 0 / 1 / 3 / 7 / 14, late sweep, ops
extension) and end to end (past_due → grace → suspended → reactivated by paying the public link while the API is
closed); flag off; operator suspension kept; trial reminder / end; scheduled change at renewal; cancel / resume;
bKash approve / decline / retry and the lost-webhook hint; Stripe through the simulator (trial, renewals, failure →
suspension → recovery, plan change replacing the subscription, portal, cancellation); the **real Stripe adapter
against an httptest fake** (request shapes, idempotency keys, signed fixture events, forged / tampered / unsigned /
expired refused, replay dedupe, foreign customer and Connect events ignored, invoice mirroring, deletion); tenant
isolation and forced RLS; owner-only manage; ops actions (confirmation, audit, `as_of`); entitlement enforcement
never disabling platform modules; settings schema and rules; the periodic job path; the demo seed (idempotent, no
dunning); health counts and MRR.

0.2 (`tax_test.go`, `tax_integration_test.go`, `stripe_integration_test.go`, ops `billing_revenue_integration_test.go`, payment
`taxrates_test.go`): the decision per (issuer, customer) pair (BD→BD VAT15, AU→AU GST10, AU→abroad export / fallback / held consumer /
reviewed consumer, every locked pair), unregistered and unconfigured issuers; the **country lock** (schema, read-time rules, decision,
settings store); inclusive / exclusive amounts and half-up rounding per line (BD) and per document (AU, 100.5 → 101 cents; 2 × 100.5 →
201); buyer-details thresholds (Tk 25,000 exclusive, A$1,000 inclusive) and the strict purchase; fiscal-year numbering; BD invoices
end to end (columns, snapshot, lines, attempt amount, event payload, exclusive basis); VDS (amount due, no dunning, certificate,
revenue and tax summary); a refused purchase uses no number; international customers through the simulator (0 % export rate, mirrored
GST 5.36 on A$59); legacy invoices untouched; credit notes (numbers, pro rata and remainder tax, duplicates, over-refund, 60-day
window, off-platform, partial limit, recipient threshold, unpaid invoice); the FX action (validation, correction audited, list) and
the converted total; revenue math (holder split, multi-currency, refunds, withheld VAT, outstanding at the end, MRR net, FX with a
missing currency, rows reconciling to totals, filters, invalid queries) and the tax summary; Stripe `tax_rates` form fields, reuse
from the cache and the checkout's `line_items[0][tax_rates][0]` against the fake Stripe; mirrored `total_tax_amounts`; ops authz,
JSON and CSV (decimals, CSV-injection guard, missing currency named).

bKash or Nagad (2026-12-02; `providers_test.go`, `nagad_integration_test.go`, `tax_test.go`): rails → providers → holders
(contract and billing agree), invoice accounts, readiness without credentials / with Nagad only, kill flags per provider, the
collection notice naming the usable wallets, payment caps per provider; BD `pay_providers` (and Stripe-only for AU); a refused
provider issues no invoice; Nagad killed (503 `provider_disabled`), both killed (503 `payment_provider_unavailable`), the default
falling to Nagad; `mark_invoice_paid {account}` (never into Stripe); Nagad checkout through the simulator (return
`?payment_ref_id=&status=Success`, invoice paid on the Nagad account, forged hook ignored), revenue on the Nagad account and its holder,
the account filter and legacy `holder=bkash`; Nagad credit note (no bKash window, warning, window enforced once configured,
off-platform); Nagad decline (`status=Aborted`), retry, switch to bKash (attempt reused per provider only), pay link `?provider=`
validation, then a late Nagad capture recorded as unapplied (`?result=unapplied`, notice "(Nagad)") and idempotent under
redelivery; revenue math with a Nagad account (accounts → holder → currency, converted levels exact, tax per holder, MRR per
holder, account filter, tampered level caught by the reconciliation).

Bangladesh card contingency (2026-12-03; `contingency_test.go`, `contingency_integration_test.go`, ops `contingency_integration_test.go`,
countrypack): the tax decision (lock unchanged without the flag and for every other pair; export only with business + BIN + no AU
establishment or a review; held otherwise, never GST10; buyer details strict); dormant by default (no card in the view or plans, a card request
refused as before and creating nothing; an Australian workspace unaffected with the switch on); per-workspace switch; end to end through the
Stripe simulator (held without evidence, BIN required, checkout, trial kept, adoption only after the verified subscription, return link,
Lumetrix invoice on `OWL-INT` with `GST_EXPORT` and the snapshot warning, revenue on Stripe · Lumetrix reconciling with MRR, dunning
unchanged, switch off → 503 `card_contingency_off` with the subscription running, cancel → return to the Bangladesh rail and a patiHash BDT
purchase again); an overdue BDT invoice superseded (wallets killed, voided `superseded_by_card`, dunning ended, each holder's revenue); a
paid-up period kept as the card trial; an older card checkout paid after a newer one was opened still adopted; live mode refused without counsel and allowed (audited with the warning) after clearance; the
first invoice arriving before the subscription events (adopted, mirrored once, redeliveries change nothing); the real Stripe adapter
against the fake (team account, USD, `billing_address_collection`, markers, 0 % export rate, no card data).

Per-module billing, refunds and rates (0.3, 2026-12-07; `catalog_test.go`, `modules_integration_test.go`,
`stripe_modules_integration_test.go`, `fxfetch_test.go`, `fxfetch_integration_test.go`, payment `subscription_update_test.go`): the
default catalogue is valid and a proposal, owlEDU free, connect paid, POS coming soon, every currency priced, BD VAT5, every basis
inclusive, AUD reporting; every catalogue rule refused; the quote (core + requirements + free, reasons, best bundle, exact
allocation, yearly months, pilot free then 50 %, switch-off only of free modules, unknown / coming-soon / currency errors); BD VAT5
carved out per line; proration and allocation arithmetic; fail-safe entitlements; ladder → modules mapping; end to end on the
Bangladesh rail (quote preview, purchase with per-module VAT lines, items, entitlements, catalogue `current`), upgrade half way
(prorated Tk 1,245 started when paid, renewal price), downgrade at the period end (entitled until the renewal, dropped and billed per
module after), an unpaid upgrade adding nothing, reused on a second click, voided after the TTL without dunning, owlEDU switched off
and on with the module disabled and enabled, owner-only changes and read roles, enforced entitlements never touching platform
modules, a ladder plan moving at its renewal, the migration action (dry run, schedule, notice, trials left alone), the pilot (free,
no invoice, then 50 % on renewal, ended), the alpha and modular-plan guards, the retired ladder refused, the public catalogue and
quotes (AU GST 1/11 per document, US export yearly, BD country lock, unknown module); the card rail (checkout reused on a second
click, a duplicate cancelled and refunded with a credit note and notices, once; modules bought by checkout, upgraded in place with one
subscription and a prorated invoice, removed at the period end, a declined upgrade changing nothing); captures on closed invoices
(Nagad manual, resolved with a reference, credit only with a written request, kill switch, tenant isolation); month-end rates
(RBA and Bangladesh Bank parsers incl. format changes and stale sheets, the cross rate, proposals replaced on refetch, nothing used
before approval, approval and closing refused during the month and while rates wait, the AUD total per holder frozen, closing once,
the simulator source); the Stripe adapter's subscription update and Connect OAuth request shapes.

## 12. Known limitations and open questions

1. **Payment port gaps**: `UpdateSubscription` exists since 0.3 and is used for modules (§3.11.3); ladder-plan changes on a
   card still go through a replacement checkout (§6.2: the new one trials to the period end, so nothing is charged twice),
   and clearing `cancel_at_period_end` still goes through the portal.
2. **Suspended workspaces cannot reach the console** (identity refuses the session, the guard refuses `/v1`): they
   pay through the public pay link in their notices. Requested from platform / identity: an owner-only,
   billing-only session for suspended workspaces.
3. **RBAC** cannot express "read for owner, admin and accountant" or "owner only"; billing gates roles itself.
4. bKash recurring (agreement) charging is not used: a pay link per cycle until bKash confirms agreement terms
   (ADR-0021 counsel item 3).
5. Tax is computed (§3.5) but **not adviser-verified**: the BD rate decision (VAT15 vs VAT5 vs VATEX), patiHash's BIN and VAT
   registration, Lumetrix's GST registration and the export evidence rules are open questions (kb/legal/tax-per-market.md §9).
   Not built yet: a Mushak-6.3 / tax-invoice PDF (the API carries every field), electronic Mushak-6.3 / NBR-approved software,
   the customer country's own VAT / GST (reverse-charge wording per country needs an adviser), Stripe refunds mirrored
   automatically (refunds are recorded by ops), migrating existing Stripe subscriptions to a new tax rate (no
   `UpdateSubscription` in the port), a VDS-aware refund, credit notes executed on the provider, and VAT on a refund of an
   invoice paid partly by certificate.
7. The revenue report reads the whole period in one query (bounded to 400 days); a materialised monthly table is the next
   step at scale. The reporting total is a management view; how revenue is attributed and reported between patiHash and
   Lumetrix is counsel item Q13.
6. The event catalog section for billing is pending (§7).
8. **Bangladesh card contingency (§3.10), not built yet**: the console UI for `card_contingency` / `plans[].card` (apps are not billing's);
   `invoice.payment_action_required` is handled since 2026-12-03 (§6.2.1; the Stripe webhook endpoint must subscribe to it — runbook
   §4; founders' Q-F4 on also enabling Stripe's own confirmation email stays open); the BIN is not sent to Stripe as a `bd_bin` customer tax id (Owletly's tax profile holds the
   evidence); what happens to running card subscriptions when the switch is turned off (today: they continue — Q-F2); voiding an overdue BDT
   invoice when the card supersedes it forgives the days between its period start and the card start (a business choice to confirm);
   counsel's answers (legal Q14, P1-16, Bangladesh Bank limits) gate live use; nothing has run against Stripe test mode.

9. **Per-module billing (0.3) not built yet**: limit ENFORCEMENT (usage is counted and warned about since 2026-12-11, §3.11.8;
   enforcement comes with the first paid plans, P2-14); extra seats as an add-on (pricing.md Q-P4); a yearly ↔ monthly switch
   mid-period; the site's pricing page (UI, P2b; the console configurator is built, §3.11.7); the console's usage panel and the
   card choice in the configurator for a Bangladeshi workspace (apps; the API is built). Prices are a **proposal** until the
   founders approve them (pricing.md §4). Voided invoices reverse in the month voided since 2026-12-08 (§3.7); module purchases
   by card under the Bangladesh card contingency are built since 2026-12-11 (§3.10, §3.11.3).

## 13. Change history

* 2026-12-11 — review gaps (money batch): **usage counters with warn-first limits** (§3.11.8; P2-14): `contracts.UsageCounter`
  implemented by identity (seats), sales (orders), shield (checks) and closer (AI conversations), `GET /v1/billing/usage`, job
  `billing.usage_check`, setting `usage`, notices `usage_near` / `usage_over`; nothing enforced. **Modules on the Bangladesh card
  contingency** (§3.10): `POST /subscription/modules {…, provider: "stripe"}` (`cardModules`) and the card quote; module changes on
  the card rail while the contingency is offered (503 `card_contingency_off` otherwise), taxed as its export; items adopted from
  BDT are re-priced in the card currency; 422 `modules_not_on_card_contingency` is gone. Tests: `card_modules_integration_test.go`,
  `usage_integration_test.go`, `modules/all/usage_integration_test.go`.
* 2026-12-01 — 0.1.0: first version (ADR-0021 Flow A): plans, subscriptions, invoices, dunning, suspension through
  `tenant_suspended`, entitlements, bKash and Stripe rails, ops actions, demo seed.
* 2026-12-02 — 0.2.0 (founders' request: tax per market, revenue by holder account, bKash terms): country-locked VAT / GST on
  invoices via the platform tax engine, issuer country / registration / fiscal-year numbering, tax profiles, VAT withheld at
  source, credit notes, Stripe tax rates and mirrored invoice tax, the FX table, `Revenue` / `TaxSummary` on the port (ops reports),
  bKash collection rules and notice; migration 0003 (legacy invoices untouched).
* 2026-12-02 — 0.2.0 (founders: patiHash also holds a Nagad merchant account): Bangladeshi invoices are paid by **bKash or Nagad**
  (payer's choice; `pay_providers`, `provider` on checkout / pay / pay link, `/hooks/billing/nagad`, kill flags
  `billing.provider.{bkash,nagad}.enabled`, `credentials.nagad`, `nagad` rules); revenue on two reconciling levels — settlement
  accounts (bKash · patiHash, Nagad · patiHash, Stripe · Lumetrix) and holder entities (patiHash, Lumetrix) — with converted totals per
  level and a reconciliation (contract change: rows' `holder` is now the entity id, the account is `account`); refund rules follow the
  collecting account; a capture on another attempt of a closed invoice is recorded as unapplied instead of dropped. No migration
  (`invoices.provider` already records the account).
* 2026-12-03 — 0.2.0 (founders D-585 / D-586, built **dormant**): the Bangladesh card contingency on the subscription side (§3.10) —
  flag `billing.bd_card_contingency`, settings `bd_card_contingency_counsel_cleared` / `bd_card_contingency_currency`, the rail switch to
  Stripe · Lumetrix and back, the one-row relaxation of the country lock with a strict export rule, the counsel gate (runtime and ops),
  `card_contingency` / `plans[].card`, port extensions for ops, migration 0004 (`subscriptions.contingency`); countrypack BD
  `BillingProvidersGated = [stripe]`; payment `SubscriptionCheckoutRequest.BillingAddressRequired`. Nothing changes while the switch is off.
* 2026-12-03 — 0.2.0 (BUG-0567): renewals waiting for 3-D Secure (§6.2.1) — `invoice.payment_action_required` handled on
  `/hooks/billing/stripe` (pulled through `payment.InvoiceRetriever` before the link is stored), invoice `action_required` /
  `action_required_at` / `action_url`, banner `action_url`, pay redirects to Stripe's hosted invoice page, notice
  `payment_action_required`, reminders with the link for provider-managed subscriptions, dunning kind `action_required`;
  migration 0005. Contract additions only.
* 2026-12-07 — founders' answers: the public issuer is **"Lumetrix · Owletly team"** on both rails (B-01, NEW-4: Owletly is
  Lumetrix's trading name; no other entity name in public); the new internal issuer field `entity` (BD `patiHash`, intl
  `Lumetrix`) feeds operators' revenue and tax reports (`holder_entity`) and is never printed. *(Review 2026-12-11: it
  was served, though: `GET /v1/billing/subscription` carried `issuer.entity: "patiHash"` and invoices `legal_issuer.entity`;
  `Issuer` now serialises without it and the invoice snapshot is stored through `issuerRecord`, entity included;
  `TestBDWorkspacesChooseBkashOrNagad` checks the raw subscription and invoice bodies.)* The admin-only free plan
  **`alpha`** (`admin_only`: hidden from `GET /plans` unless current, refused by checkout and change-plan with
  `403 plan_not_offered`; every module, no limits) for the internal alpha (A-27). Plan names capitalised ("Owletly free",
  "Owletly suite: Growth"). Nagad stays a Flow A provider (subscriptions only). `LiveGates` (billing live mode, a Bangladesh
  collection account) and `PurgeAlpha` (invoice number series, the simulator's tax rates) for `owletly alpha graduate`
  ([alpha runbook](../../runbooks/alpha.md) §10).
* 2026-12-08 — money review of the alpha's phases 1-2: an upgrade still open when its period renews is voided
  (`period_ended`) and a late payment of one is refunded, never applied to the new period; modules a workspace holds stay
  priceable when an operator pauses or removes them (`QuoteInput.Held`: renewals no longer fail, the owner can keep or
  drop them); on the card rail a module already `removing` keeps its access when a later change adds a module, and the
  module update's idempotency key names the request and moves on after a refusal (`billing.subscription.modules_refused`);
  refunds go to the provider's payment id (`payment_refunds.provider_payment_id`, migration 0032: bKash refunds by
  paymentID, not trxID); a month closes only on its own rates (`rates_stale`); voided invoices reverse in the month voided
  (`RevenueFigures.voided_*`, `voids`; contract addition); the catalogue marks a ladder plan's modules `current`. Tests:
  `money_batch_integration_test.go`.
* 2026-12-07 — 0.3.0 (Phase 2 P2a-P2e; founders' B-10, NEW-7, P2-05, P2-14, P2-09, P2-08, Q-7, P1-03): per-module billing — the
  catalogue (`catalog`: core, paid and free modules, bundles, pilot terms; prices a proposal, `pricing.md`), the modular plan
  `modules` and `subscription_items`, quotes with the invoice's own tax, the configurator (purchase, upgrade at once with a prorated
  `upgrade` invoice, downgrade at the period end, free modules switched at once), fail-safe entitlements, the pilot (free until
  CF-24), the ladder marked legacy with `offer_legacy_plans` and `billing.migrate_to_modules`, the public catalogue and quote; the
  card rail updates subscriptions in place (`payment.SubscriptionUpdater`); BUG-0571 fixed (open checkout reused, a duplicate
  subscription cancelled and refunded); money paid twice refunded to the paying wallet or card (`payment_refunds`, job
  `billing.refund`, flag `billing.auto_refund`, Nagad manual, credit only on a written request); month-end rates fetched from the
  RBA and Bangladesh Bank, approved by a person, months closed with the AUD total per holder (`fx_proposals`, `revenue_months`,
  job `billing.fx_fetch`); defaults: BD VAT5, every price tax-inclusive, AUD reporting. Migration 0006.
* 2026-12-07 (platform engineer, alpha-plan P2u and P3-13): **customers who withhold VAT** (founders' P2-07 option 1, D-1053):
  the declaration needs the BIN (9-13 digits; `bin_required`) and an operator's review (`billing.review_withholding`;
  until approved the full VAT is charged, with an invoice warning; a changed declaration or BIN clears it), the queue
  `billing.withholding_queue`, the Mushak-6.6 deadline (settings `withholding.certificate_days` 30,
  `reminder_days_before` 7) with owner alerts and a daily list to the named chaser (`withholding.chaser_name` /
  `chaser_email`) by job `billing.vds_certificate_alerts` (`withholding.go`, migration 0021,
  `TestWithholdingNeedsBINReviewAndCertificates`); **early wallet warning** (P3-13, D-1098): health degraded as soon as
  either switched-on Bangladeshi wallet lacks credentials (`bd_wallets_missing_credentials`; `wallet_readiness.go`,
  `TestWalletsMissingCredentials`).
