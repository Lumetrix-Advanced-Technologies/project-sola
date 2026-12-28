# billing — Owletly · Billing module

> Status: Living · Owner: billing team · Created 2026-12-01 · Last reviewed 2026-12-11 (founders' approval of the v2 prices, D-1130 to D-1136: tiers on sale, plan token rollover, pack refunds within 3 business days; action tokens, ADR-0027; before: per-module billing, upgrades and refunds, AUD month-end rates; Phase 2 P2a-P2e)
> Manifest: `services/core/internal/modules/billing/module.go` · Version: 0.4.1 · Tier: platform
> Action tokens (2026-12-11, founders' D-1121 to D-1126; prices approved D-1130 to D-1136): [ADR-0027](../../adr/0027-action-tokens.md) (Accepted) · catalogue [`kb/product/pricing-v2.json`](../../product/pricing-v2.json) (v2.1, approved) · §3.14
> Founders' answers of 2026-12-07: B-10, NEW-7, P2-05, P2-14, P2-09, P2-08, Q-7, P1-03, C-06 (D-1049, D-1058-D-1060, D-1084, D-1086, D-1095, D-1101, D-1104) ·
> [ADR-0026 §5](../../adr/0026-alpha-on-production-and-sovereign-stack.md) · price proposal: [`kb/product/pricing.md`](../../product/pricing.md)
> Decision: [ADR-0021](../../adr/0021-payment-providers.md) (Flow A) · Rails: [ADR-0019](../../adr/0019-country-packs.md) country packs ·
> Tax research (not advice, not adviser-reviewed): [`kb/legal/tax-per-market.md`](../../legal/tax-per-market.md),
> [`kb/legal/bangladesh-payments-and-bkash.md`](../../legal/bangladesh-payments-and-bkash.md) · Tax engine: `internal/platform/taxpack` (`contracts.TaxRegimes`, books) ·
> Card contingency (D-585 / D-586): [`stripe-bd-cardholders.md`](../integrations/stripe-bd-cardholders.md), §3.10 below

## 1. Purpose

billing is **Flow A** of ADR-0021: a merchant (tenant) pays **Owletly** for its Owletly subscription. It owns the plan
catalog, the one current subscription per workspace, the platform invoices, dunning, owner notices and
entitlements, and maps subscription state onto `platform.tenants` (plan label, `tenant_suspended`).

The **rail follows the workspace's country pack** (via `contracts.Workspace`, never by branching on a country code):

| Pack | Rail | Collection | Currency | Legal issuer (settings) | Who renews and retries |
|---|---|---|---|---|---|
| BD | `bkash` (the Bangladesh rail) | `owletly_managed` | BDT | `issuer_bd`: "Lumetrix · Owletly team" (issued by Lumetrix, the one issuer; B-01, D-1081, ADR-0028) | billing: an invoice and a pay link each cycle, paid by **bKash or Nagad** (the payer's choice; both settlement accounts of Lumetrix, founders 2026-12-02 / D-1675), Owletly-run dunning |
| every other country (INTL) | `stripe` | `provider_managed` | USD (AUD for Australia) | `issuer_intl`: "Lumetrix · Owletly team" (issued by Lumetrix) | Stripe Billing on the team's Stripe account; billing mirrors verified webhooks |
| BD, **card contingency** (dormant; only while `billing.bd_card_contingency` is on, §3.10) | the subscription **moves** to `stripe` | `provider_managed` | USD (`bd_card_contingency_currency`) | `issuer_intl`: "Lumetrix · Owletly team" (issued by Lumetrix) | Stripe Billing, exactly as INTL; back to `bkash` when the card subscription ends |

The collection is chosen by **capability** (`payment.Capabilities.Recurring`), not by provider name: a provider
that runs subscriptions itself is `provider_managed`, any other is paid by link per cycle (`owletly_managed`). Owletly is
presented as one Owletly team: the public issuer on invoices and the subscription summary (`legal_issuer`) is
"Lumetrix · Owletly team" on every rail, and the legal entity behind it is **Lumetrix on every rail** (D-1675, [ADR-0028](../../adr/0028-lumetrix-sole-owner.md):
Owletly's sole owner, seller of record and invoice issuer; setting `issuer.legal_name`, shown only in operators' reports and
as the seller's `legal_name` on the invoice tax snapshot; the per-rail `issuer_*.entity` field is deprecated and derived from it)
(B-01, D-1081) — counsel item 1 of ADR-0021 decides the final wording, which is a setting.

**Since 0.3 (2026-12-07) every module is billed separately** (§3.11): a workspace picks modules from the catalogue, sees
the tax-inclusive total and pays only for what it uses; adding modules is immediate with a prorated charge, removing
them takes effect at the period end (§3.11.4); money paid twice is refunded to the paying wallet or card (§3.12,
BUG-0571 fixed); the revenue report totals in AUD with month-end rates fetched automatically and approved by a person
before a month closes (§3.13).

Since 0.2 billing also computes **VAT / GST on Owletly's own invoices, country-locked to the rail's regime** (§3.5),
records **refunds as credit notes** (§3.6) and reports **revenue per settlement account and per holder** (bKash, Nagad and
Stripe, every one Lumetrix's since ADR-0028; the holder level is one row per currency: BDT = bKash + Nagad, AUD / USD =
Stripe) with a reporting-currency total over a dated FX table and a reconciliation of the levels (§3.7), exposed to ops
(`GET /ops/v1/billing/revenue`, `/tax-summary`; `?holder=patihash` is a 400 since 2026-12-22, `?holder=lumetrix` or nothing).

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
| Provides | `contracts.Billing` (`Subscription`, `Entitlements`, `Revenue`, `TaxSummary`; the port also offers ops' optional `Stats`, and since 2026-12-03 `CardContingencyGate` / `CardContingencyDetail` for ops' Bangladesh contingency panel; since 2026-12-12 `SuspendedPayment` (`contracts.SuspendedPayLink`, identity's sign-in of a suspended workspace's owner, §10) and `RecentInvoices` (`contracts.BillingInvoices`, ops' tenant billing view); since 2026-12-25 `ProductTiers` (`contracts.ProductTiers`: the v2 product tiers a workspace holds, derived as token metering derives them without writing, an operator's tier kept; pilot gates the autopilot's `act` mode on the owlERP tier, D-1681, public beta C3)); since 2026-12-11 the optional **`contracts.Tokens`** (`Charge`, `Reserve`, `Settle`, `Release`, `Balance`; §3.14) |
| Uses (optional) | `contracts.TaxRegimes` (books: the effective tax registry with operator overrides); falls back to `taxpack.Builtin()` |
| Consumes | `identity.tenant.created` (starts the trial), `shield.assessment.completed` (meters a full Shield check, §3.14) |
| Publishes | `billing.subscription.{started,updated,past_due,suspended,reactivated,cancelled}`, `billing.invoice.{issued,paid,voided}`, `billing.payment.failed`, `billing.credit_note.issued`, `billing.tokens.{granted,low,empty,expired}` |
| Permissions | `billing.read` (owner, admin, accountant), `billing.manage` (owner only) — see §10 |
| Flags | `billing.tokens_metering` (on; kill switch of token metering, §3.14) and `billing.meter.<action>` (on; one per metered action: `ai_chat`, `auto_reply`, `ai_draft`, `confirmation_call`, `sms`, `sms_branded`, `whatsapp_utility`, `whatsapp_marketing`, `shield_full_check`, `live_session`), `billing.auto_refund` (on; kill switch of automatic refunds, §3.12), `billing.suspend_on_nonpayment` (on), `billing.enforce_entitlements` (off), `billing.live_mode` (off), `billing.provider.bkash.enabled` (on), `billing.provider.nagad.enabled` (on) — per-provider kill switches of the Bangladesh rail (2026-12-02); `billing.bd_card_contingency` (**off**; global or per workspace) — the Bangladesh card contingency (2026-12-03, §3.10) |
| Actions | 0.4 (§3.14): `billing.grant_tokens`, `billing.approve_token_grant`, `billing.list_token_grants` (global), `billing.adjust_tokens` (dangerous), `billing.set_tiers`, `billing.migrate_to_tiers` (global), `billing.token_statement`; 0.3: `billing.set_modules`, `billing.enrol_pilot`, `billing.end_pilot`, `billing.migrate_to_modules` (global), `billing.list_refunds` (global), `billing.resolve_refund` (dangerous), `billing.fetch_fx_rates`, `billing.list_fx_proposals`, `billing.review_fx_rates`, `billing.close_month` (dangerous), `billing.list_revenue_months` (all global); earlier: `billing.set_plan`, `billing.extend_trial`, `billing.mark_invoice_paid` (dangerous), `billing.void_invoice` (dangerous), `billing.run_dunning` (global), `billing.sync_from_stripe`, `billing.reactivate_tenant`, `billing.set_fx_rate` (global), `billing.list_fx_rates` (global), `billing.record_refund` (dangerous), `billing.record_vds_certificate`, `billing.review_tax_profile` |
| Jobs | `billing.sweep` (every hour) → `billing.tenant` (one per workspace needing attention); `billing.refund` (one per refund owed, §3.12); `billing.fx_fetch` (every 6 hours, §3.13); `billing.usage_check` (every hour, §3.11.8); tokens (§3.14): `billing.tokens_grant_period`, `billing.tokens_expire`, `billing.tokens_low_check` (hourly), `billing.tokens_reservations` (every 5 minutes), `billing.tokens_retry` (one per fail-open charge) |
| Integrations | `payment.bkash`, `payment.nagad`, `payment.stripe` (kind owned by `payments`), with the team's PLATFORM credentials |
| Metrics | `billing_invoices_issued_total{rail,kind}`, `billing_invoices_paid_total{rail}`, `billing_payments_failed_total{rail}`, `billing_webhooks_total{provider,outcome}`, `billing_subscription_transitions_total{to}`, `billing_tokens_metered_total{action,outcome}`, gauges `billing_subscriptions{status}`, `billing_mrr_minor{currency}` (refreshed by health) |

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
  `cancelled`. **Resume** clears it (Stripe: in place, `payment.SubscriptionResumer`, §6.2). A trial cancelled this
  way keeps status `trialing` but its banner is `cancel_scheduled` ("Your <plan> trial ends on <date> and will not
  continue; the workspace then moves to the free plan"), never `trial` / `trial_ending` / "Choose a plan", and the
  `trial_ending` reminder says the same (BUG-0495, 2026-12-13).
* The `trial_ending` reminder notice ("Your trial ends soon … Choose a plan") is **dismissed by billing** in the
  transition that makes it outdated (`txn.save` → `trialNoticeOutdated`): the trial is bought (a paid plan on a wallet,
  or a card subscription adopted, which keeps the rest of the trial), it ends, an operator moves its end date
  (`billing.extend_trial`; the sweep then sends the reminder of the new date), or the owner withdraws the cancellation
  the reminder confirmed ("will not continue"; the billing page's banner still shows the trial's end; scheduling a
  cancellation keeps the reminder). Before, only the owner could dismiss it,
  so it still asked them to choose the plan they had bought (BUG-0989, 2026-12-19). `?all=true` still lists it, with
  `dismissed_at`.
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

Every rail is issued by **Lumetrix** (ADR-0028); the rail's profile names the regime. The seller line of the tax snapshot
(`tax.issuer`) is the public name "Lumetrix · Owletly team" with, from setting `issuer`, the `legal_name`, the registered
address (`address_lines`, the profile's address until recorded), the billing `email` and the **ABN** as its own field `abn` on
both rails once set. The registration `id_label` / `id` stays the regime's — the profile's `registration_id` under the regime's
label: the **BIN** on the Bangladesh rail (the one id a Mushak-6.3 requires; the ABN never replaces it and the missing-BIN
warning stays), the ABN itself on the international rail (the console prints the ABN as a second seller line only where it
is not already the registration). The console's invoice document (apps/console `InvoiceDetail`, `lib/tax.ts`) prints the
seller from the snapshot: the public line, the legal name when it differs from it, the registered address (the snapshot's,
else the legal issuer's), the registration, the ABN and the email. The Bangladesh profile has no default address, so a
Bangladesh invoice prints none until `issuer.address_lines` is recorded (runbooks/tax.md §10 gate 2). On Bangladesh invoices only, and
only once setting `bd_collection_agent` is recorded, the snapshot carries one extra legal line `tax.collection_agent`
(name, address, BIN), printed under the seller as "Collected on behalf of the seller by <name>, BIN <bin>" and repeated on the
credit-note rows ("Issued by <legal name>, BIN <bin>" plus the agent line): the Bangladesh-registered collection agent holding
a wallet merchant account on Lumetrix's behalf — never a holder, never in merchant-facing lists (CF-01 open).

| Rail (regime profile) | Regime country (setting) | Customer | Rule (setting `tax.rules`) | Default code | Title |
|---|---|---|---|---|---|
| Bangladesh rail (bKash, Nagad) | `issuer_bd.country` = **BD** (schema-locked) | BD | `BD.domestic_code` ∈ `VAT15` \| `VAT5` \| `VATEX` (C-BD-6) | `VAT5` since 2026-12-07 (P1-03, D-1049: IT-enabled services; not adviser-verified, CF-01 / CF-04; `VAT15` before) | "Tax Invoice" (Mushak-6.3) |
| Bangladesh rail | BD | any other country | — | **refused** (`billing_country_locked`) | — |
| international rail (Stripe) | `issuer_intl.country` = AU (never BD) | AU | `AU.domestic_code` | `GST10` | "Tax invoice" |
| international rail | AU | elsewhere, business, no AU establishment (or operator-reviewed) | `AU.foreign_code` | `GST_EXPORT` 0 % (s.38-190 item 2) | "Tax invoice" |
| international rail | AU | elsewhere, evidence missing / AU establishment | `AU.foreign_fallback_code` | `GST10` (C-AU-3) | "Tax invoice" |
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
  In Bangladesh the view's withholding note ("… you pay invoices net of VAT by bKash or Nagad …") names only the wallets
  that can take a payment now, the same list as the subscription view's `collection_notice` (an ops kill flag
  `billing.provider.bkash` / `.nagad` removes one; BUG-0993, 2026-12-19).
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
(`vds_refund_manual`: handled with the adviser). Since 2026-12-22 (ADR-0028) a credit note carries the **same seller line as a new
invoice** (`tax.issuer`: the public name "Lumetrix · Owletly team" with setting `issuer`'s legal name, address, email, the regime's
registration and the ABN as at the refund; the invoice snapshot's `tax.country` names the regime — the rail profile's current
country only for a legacy invoice — so the seller country and the agent decision match the credit note's regime even after an
operator moved the international profile) and, on the Bangladesh regime only and only when `bd_collection_agent` is set, the
agent's legal line (`tax.collection_agent`); credit notes recorded before carry neither, and neither key is on the wire for them
(`omitzero`; the SDK's optional fields) (`creditNoteParties`, tests
`TestBDInvoiceIssuerIsLumetrix`, `TestAgentLineOnlyWhenSet`).

### 3.7 Revenue by settlement account and holder entity

`contracts.Billing.Revenue(RevenueQuery{From, To, FromDate, ToDate, ReportingCurrency, Holder, Account, Currency})` (ops: `GET /ops/v1/billing/revenue`,
CSV with `?format=csv`) reads every tenant's invoices and credit notes in one platform read transaction and aggregates (pure
`buildRevenue`) on **two levels that always reconcile** (founders, 2026-12-02):

* **Period** (BUG-0548, 2026-12-12; per RAIL since ADR-0028): months are counted in each rail's filing time zone (Bangladesh
  rail: Asia/Dhaka, `issuer_bd.timezone`; international rail: Australia/Sydney, `issuer_intl.timezone`), so a period given as
  **calendar dates** (`FromDate` / `ToDate`, `to` exclusive; ops: `from` / `to` as `YYYY-MM-DD`, and the default current month)
  is those days **in each rail's zone** too: each rail's figures start and end at its own midnight, every invoiced, collected,
  refunded or voided figure falls in a month inside the period (an outstanding balance stays under its invoice's month of issue,
  which can be earlier: an October invoice still unpaid at the end of December is a `2026-10` row of a December report,
  BUG-0992), and `billing.close_month` freezes each rail's own month (it used to bound both rails by the Australian month while
  the rows were labelled in Dhaka time). The report echoes `from_date` / `to_date`; `from` / `to` then carry the dates at
  00:00 UTC. A period given as **instants** (RFC 3339 on either side) is the same on every rail, so a row near its edges can
  name a neighbouring month (the report's notes say so). A single reporting zone (UTC or one, founders' Q46 / P3-10) remains
  open as a possible `reporting_tz` setting. The tax summary and the token figures follow the same bounds (a token bucket its
  settlement account's rail; a promotional bucket, which has no account, its workspace's, by its subscription's rail).
  With one holder the zone is a property of the rail's filing calendar, not of a legal entity: keying periods by holder would
  collide (two zones, one key).

| Settlement account (`account`) | Holder (`holder`) | Rail |
|---|---|---|
| `bkash` — bKash merchant account | `lumetrix` — Lumetrix (AU; `holder_entity` = setting `issuer.legal_name`; public issuer Lumetrix · Owletly team) | Bangladesh (`bkash`) |
| `nagad` — Nagad merchant account | `lumetrix` | Bangladesh (`bkash`) |
| `stripe` — Stripe account | `lumetrix` | international (`stripe`) |

The holder level (`by_holder`) is therefore **one row per currency** (BDT = bKash + Nagad; AUD / USD = Stripe), equal to the
currency row; `?holder` accepts `lumetrix` or nothing (`patihash` → 400 `validation_failed`; a legacy `?holder=bkash|nagad|stripe`
is still read as the account filter). Under an `?account` filter, holder-level MRR covers the account's **rail**. Closed-month
snapshots (`revenue_months.totals`) written before 2026-12-22 were relabelled by migration 0076 (`holder` patihash → lumetrix,
`holder_entity` patiHash → Lumetrix) and otherwise left as frozen history: a month closed with two holder rows keeps two rows
(both `lumetrix`), its `holder_country` "BD" and any prose note naming patiHash — operators reading an old month should expect
that; the account rows and the total are unchanged.

* An invoice's **account** is the provider that collected it (`invoices.provider`, set on payment, or by the operator's
  `mark_invoice_paid {account}`); an unpaid invoice is shown under the account it was last offered on, else the rail's default —
  it may move to its holder's other account when paid, its holder never changes. A refund leaves the account that collected the
  invoice. Names and time zones come from the issuer settings (the holder is the rail's issuer).
* Groups: account × currency × plan × month in the holder's time zone (`rows`), account × currency (`by_account`), holder × currency
  (`by_holder` = the sum of its accounts), currency (`by_currency` = the sum of the holders). Filters: `holder`, `account` (a legacy
  `holder=bkash|stripe` is read as the account), `currency`.
* **Figures** (group currency, minor units): invoiced (issue date; total / net / tax; an invoice voided in its own month never counts,
  one voided in a later month counts in its issue month and is **reversed in the month it was voided** — `voided_minor`,
  `voided_net_minor`, `voided_tax_minor`, `voids` — so a closed month never changes; founders' P2-08, 2026-12-08; a period that ends or
  starts inside a month is reported as at its own end, BUG-0548: an invoice not voided yet when the period ends counts in it and is
  outstanding at that end, and its later void is reversed in the period it falls in, so a past period never changes either), collected (payment date: cash
  received = total − VAT withheld), VAT withheld (paid VAT, never a receivable), tax collected (incl. withheld), refunded (credit-note
  date; total / tax), outstanding (owed at `To`, under the month of issue), **net revenue excluding tax** (paid nets − refund nets),
  counts. Tax per **regime** × currency (`tax_by_regime`, holder always `lumetrix`; legacy invoices under `LEGACY`) is never
  netted across regimes (C-REV-2) and never split by account: the BD VAT is Lumetrix's whichever wallet collected the money.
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
  taxable value and output tax of invoices issued, tax on invoices paid, VAT withheld, certificates pending, credit notes, voids, net tax
  (output tax − credit-note tax − voided tax), `verified_by_adviser`; legacy invoices are counted apart. Voids follow the revenue
  report's rule (P2-08, D-1442; BUG-0990, 2026-12-18): an invoice voided in a later month, or after the period ends, stays in its
  issue period's invoice basis and is reversed where the void falls (`voids`, `voided_taxable_minor`, `voided_tax_minor`: a decreasing
  adjustment), so a filed Mushak-9.1 / BAS support sheet never changes after filing and both reports agree month by month; one voided
  in its own month (inside the period) counts in neither. Before, a later void took the invoice out of its issue month and no month
  showed the reversal.

### 3.8 bKash collection rules (research)

From [`bangladesh-payments-and-bkash.md`](../../legal/bangladesh-payments-and-bkash.md) §3 (setting `bkash`, with `source_note` and
`verified_by_adviser`): collection is a **pay link per cycle** (`collection_mode` enum has only `pay_link_per_cycle`): every payment is
authorised by the merchant with wallet number, OTP and PIN on bKash's page; nothing is debited automatically and Owletly runs no charge
attempts of its own (bKash Subscription Payment / Direct Charge need enablement, fixed amounts and counsel: R5, R6, Q2, Q6). The
subscription view carries `collection_notice` (English and Bangla; the VDS instruction when declared). Optional cap
`max_payment_minor` (422 `payment_amount_over_limit`); bKash's own limit errors are shown as returned (R11). Refund window and partial
refund limit as §3.6 (R8). Records are kept (no deletion; Bangladesh: 12 years, R16).

### 3.9 Bangladesh: bKash or Nagad (founders, 2026-12-02)

Owletly has a bKash **and** a Nagad merchant account (both settlement accounts of Lumetrix, ADR-0028; a Bangladesh-registered
collection agent, if a wallet ever requires one, is a legal line on the invoice — setting `bd_collection_agent` — never a holder);
a Bangladeshi workspace pays each Owletly invoice with either, its choice at pay time. Both providers (`countrypack.BillingProviders`: `[bkash, nagad]`, bKash the default) are **enabled by default** (flags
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
holder Lumetrix · Owletly team, settlement account `stripe`, invoices mirrored from Stripe's verified invoices on the **international
sequence** (`OWL-INT-<calendar year>-…`), tax under Lumetrix's regime (AU GST). The subscription carries `contingency = 'bd_card'`.

The comparison below is the reasoning of 2026-12-08 (D-609, D-611), when the Bangladesh rail's issuer was patiHash; since
ADR-0028 (2026-12-22) Lumetrix issues both rails, so option A's entity-crossing arguments no longer apply — option B stands for
its tax reasons alone (an export to an overseas business, `GST_EXPORT` with evidence; one regime per invoice; one currency).

| | A. Bangladesh-rail BDT invoice paid by a Stripe one-off payment | **B. The subscription moves to the international / Stripe rail (chosen)** |
|---|---|---|
| Who issues, who receives the money | patiHash issues, **Lumetrix's** Stripe account receives: issuer ≠ holder, an intercompany receivable, Lumetrix collecting for patiHash (an agency arrangement that needs the P1-16 agreement first) | Lumetrix issues **and** receives: one entity per invoice, no money crosses between the entities |
| Tax | patiHash's BD VAT (Mushak-6.3) on money received offshore by another entity | Lumetrix's own regime: an export to an overseas business (`GST_EXPORT`) only with evidence, else held (ADR-0022 G3) |
| Revenue report | breaks the rule "an invoice's holder is its rail's issuer" (patiHash's invoice in Lumetrix's account) | unchanged rules: account `stripe`, holder `lumetrix`, the levels reconcile |
| Currency, renewal | BDT through Stripe adds a 2 % conversion; a new one-off payment every cycle, Owletly-run dunning | USD (research §3); Stripe renews automatically; the same grace / suspension clock as every card subscription |
| Code | a second collection path for Bangladeshi invoices | the existing Stripe rail (§6.2), plus the rail switch and its return |

B keeps tax, issuer and revenue-holder attribution correct by construction and is the legally cautious choice: no entity ever collects
another entity's invoice. Its open questions are counsel's (Lumetrix's Bangladeshi exposure, legal Q14 and decision report P1-16; the
Bangladesh Bank card limits for a business paying a foreign SaaS), which is why live use is gated (below).

**What the merchant sees** (API; in the console: Plan & billing → "Pay by card", "Paid by card" once the subscription is on the card rail; `CardPaySection` in
`apps/console/src/modules/billing/components/CardContingency.tsx`, whose doc comments quote that rendered label, checked by `components/screenLabels.scan.test.ts` (BUG-1056); card prices on Choose a plan, `pages/Plans.tsx`): `GET /v1/billing/subscription` → `card_contingency` (present
only while the card is offered to this Bangladeshi workspace, or while it is on the card rail): `offered`, `active`, `provider: stripe`,
`currency`, `issuer`, `holder`, `ready`, `mode`, `reason` (`credentials_missing` | `contingency_off` | `counsel_not_cleared`) and a
`notice` (English and Bangla: renews automatically on the card in USD, invoices issued by the card rail's public issuer, Lumetrix · Owletly
team (it adds "instead of" the bKash rail's issuer only if the two settings differ), the card must be
enabled for international online payments, the bank's own charges and Bangladesh Bank limits apply). `GET /v1/billing/plans` → each paid
plan carries `card {amount, interval, tax_label, issuer, tax_review_required}` while offered. `pay_providers` is unchanged (bKash and
Nagad): **the card never pays a BDT invoice** — it replaces the Bangladesh-rail subscription. Buying: `POST /subscription/checkout` or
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
   subscription metadata `owletly_plan`, `owletly_ref`, `owletly_contingency`, `owletly_country`. Trial: an Owletly trial keeps its remaining days; a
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
   `card_contingency_ended`; audit `billing.card_contingency.ended`. Its next purchase is a Bangladesh-rail BDT invoice again.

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
| `paid` | billed per module; `requires` adds dependencies (closer → checkout, live → closer) | checkout, closer, shield, connect, pulse, live, play, try; `pos` ("owlERP POS": the point of sale alone — branches and warehouses are part of base since the public beta's track B1 and counted as the `locations` limit, §3.11.8) **available** since track B3 (2026-12-25), switching the `pos` module ([pos.md](pos.md)); POS outlets are **counted** since track B9 (the warn-first `pos_outlets` limit, §3.11.8: branches with a register not archived, against ERP Pro's one included outlet plus the outlets bought); the v2 POS outlet add-on (`pos_outlet`, product "owlERP POS outlets": extra outlets, no offline sales promised) stays `coming_soon` — putting a new priced item on sale is the founders' call now that the count exists — and ERP Pro's `pos_one_outlet_when_available` reads "One POS outlet included" (`TestCatalogCopyMatchesWhatShipped`) |
| `free` | free and optional: on unless the owner switches it off (B-10) | `edu` (owlEDU) |

Each module names the platform modules it switches on (`modules`), its limits (summed over the workspace's modules: base
3 seats, closer 1,000 AI conversations, shield 1,000 checks) and a **monthly, tax-inclusive price per currency** (BDT,
USD, AUD; minor units). **Bundles** (`social_seller`, `multichannel`, `suite`) are optional discounts: the bundle with the
largest saving whose modules are all selected replaces their list prices. A yearly selection costs `annual_months` (10)
months. The default prices are engineering's **proposal** of 2026-12-07 ([`pricing.md`](../../product/pricing.md)): since the
founders approved plans and tokens instead (pricing v2.2, §3.14) this is the **legacy v1 catalogue**, which prices only workspaces
that pay per module. `catalog.status` stays `proposal` (the founders never approved these v1 prices) unless an operator records
their approval (`approved_by`, `approved_on`); the default `note` says it is the legacy catalogue superseded by v2.2 (N-06).
Read-time rules (503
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
`Cache-Control: public, max-age=300`. The two GETs answer a simple request (no preflight) with
`Access-Control-Allow-Origin: *` (no credentials) from every origin, also when `OWLETLY_CORS_ORIGINS` is empty, and do
not vary by `Origin` (`httpx.AnyOrigin`, 2026-12-28, hosting-topology EDGE-9), so a CDN or shared cache in front of the
API keeps one copy for every caller. There is no OPTIONS route: a GET that needs a preflight (a header outside the Fetch
safelist, such as `X-Request-ID`) works only from an origin in `OWLETLY_CORS_ORIGINS`, so a browser caller sends
`Accept` only, as the SDK's `billing.publicCatalog` does (pinned by `billing.test.ts`). The POST quote keeps the
platform's CORS list. The country picks the rail and billing currency (country lock: Bangladesh is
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
`shield_checks`, `locations`, `pos_outlets`; absent = unlimited) are **counted by the module that owns the data** and only **warned about** — the
founders' P2-14 recommendation "warn first, enforce with the first paid plans". Billing never reads another schema: each
counting module implements `contracts.UsageCounter` (`CountUsage(ctx, tenantID, key, from, to) (n, ok, err)`) as an optional
extension of the port it already provides, asserted at call time.

| Key | Counted by | What counts | Period |
|---|---|---|---|
| `seats` | identity (`contracts.Workspace`) | memberships not disabled (owners included; a pending invitation is not a seat) | now |
| `orders_per_month` | sales (`contracts.Orders`) | orders that left draft (`confirmed_at`), imported channel orders included | month |
| `shield_checks` | shield (`contracts.Risk`) | risk assessments, re-assessments included, the demo seed's excluded | month |
| `ai_conversations` | closer (`contracts.Messenger`) | conversations with at least one AI message | month |
| `locations` | stock (`contracts.Branches`) | the branches and warehouses in use: warehouses not archived (every live branch has a live default warehouse); the ERP tiers' "1 location" / "up to 3 locations" (public beta, track B1) | now |
| `pos_outlets` | pos (`contracts.POSDays`) | the POS outlets: branches with at least one register not archived (an outlet is a shop, not a till: two registers of one branch are one outlet); the limit is the outlets the tiers include (ERP Pro's `pos_outlets_included`: 1) **plus** the outlets bought (the `pos_outlet` add-on's `pos_outlets` × its quantity), summed by `tierLimits` for the tier quote and `tierEntitlements` alike, not the highest like the other tier limits; a v1 `pos` module or a selection with neither has no outlet limit (public beta, track B9). **Never `near`** (`noNearWarning`, B9 review): an outlet is opened deliberately and bought one by one, so running the outlets a plan has (ERP Pro's one) is `ok` at 100 %, and the owner is told once an outlet past the limit has a register (`over`) | now |

The month is the calendar month in the workspace's time zone. `GET /v1/billing/usage` (read roles) →
`{plan, period_start, period_end, timezone, warn_percent, enforced: false, items[{key, label, period, used, limit?, percent,
state}]}` with `state` `ok` | `near` (at or above `usage.warn_percent`, default 80; never for `pos_outlets`) | `over` | `unlimited` | `unknown` (the counting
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
  `refund_due` (and `payment_unapplied`) naming what paid by its display name, "the bKash wallet", "the Nagad wallet" or "the
  card", never the provider id (`payerText`, N-04), and job `billing.refund`, which refunds on the provider that took the
  money (bKash, Stripe) by the provider's
  own payment id (`provider_payment_id`, migration `0032_refund_payment_id.sql`: bKash refunds by its paymentID, while
  `payment_ref` — the deduplication key — is its trxID; refunding by the trxID always failed); **Nagad has no
  refund API** → `manual_required`; above `refunds.max_auto_minor` per currency (Tk 50,000, US$500, A$750) or with flag
  `billing.auto_refund` off → `manual_required`; a bKash refund whose answer was lost after it reached bKash (a timeout,
  a dropped connection or a 5xx; bKash takes no idempotency key, so it is never sent again) → `manual_required`, whose
  failure says to look in the bKash panel first (BUG-1002). A refund is claimed before its provider call
  (`payment_refunds.sending_since`, migration `0075_refund_sending.sql`): while a call is under way (5 minutes) a second
  caller — the job's retry, an operator's `retry` — gets 409 `refund_in_flight` (the job tries again after 5 minutes);
  a claim left by a call that ended without its outcome recorded (the process killed, a failed write) sends the refund
  again to Stripe or the simulator, which honour the idempotency key, and turns a bKash refund `manual_required` with
  the same "look in the bKash panel" failure. An operator's `retry` sets the refund pending under its lock, so a refund
  the job settled meanwhile is refused (409 `refund_settled`) instead of being sent again
  [`TestRefundJobNeverSendsOneRefundTwice`]. A refunded duplicate card payment also gets a credit note on its mirrored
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
  `billing.review_fx_rates {month, decision: approve | reject, note}` (422 `month_not_ended` until the month has ended in
  every rail's filing zone (Asia/Dhaka, Australia/Sydney; §3.7, ADR-0028) and in UTC — 00:00 UTC on the 1st, both zones
  being ahead of UTC; the same instant as closing and as the ops Month-end panel, BUG-0548; approved rates enter
  `billing.fx_rates` dated as published, audited with the reviewer; `billing.set_fx_rate` stays for corrections).
* `billing.close_month {month, note}` (dangerous) freezes the month into `billing.revenue_months` (reporting currency,
  the AUD total with its per-holder and per-account breakdown, the rates used; each rail's own month in its filing time
  zone, §3.7, BUG-0548): refused while the month runs (until it has ended in every rail's zone and in UTC), while a
  proposal waits (`rates_not_reviewed`), while a currency has no approved rate (`rates_missing`), while a rate it would
  use is dated before the month and was not approved for it (`rates_stale`: the report falls back to older rates, so a month whose fetch failed or
  whose proposals were rejected would otherwise close at last month's rates with nobody approving one; approve the
  month's proposals or enter its rate with `billing.set_fx_rate`) or when the report does not reconcile; a closed month's
  rates never change (`month_closed`).
* The revenue report (`GET /ops/v1/billing/revenue`) defaults to AUD: `total` and `total.by_holder` / `by_account` are the
  converted figures.

### 3.14 Action tokens (0.4, 2026-12-11; ADR-0027; founders' D-1121 to D-1126, approved D-1130 to D-1136)

The founders moved billing to **usage-based action tokens** (D-1124): Owletly sells prepaid tokens and meters every metered
action; each product offers a Free start, Pay as you go and monthly plans with an included allowance. The design is
[ADR-0027](../../adr/0027-action-tokens.md) (**Accepted** 2026-12-11: the founders approved the prices, Q-T1 to Q-T7, D-1130 to
D-1136) and the catalogue is [`pricing-v2.json`](../../product/pricing-v2.json) (v2.1, `status: approved`). Code: `pricing.go`
(catalogue, validation), `pricing_quote.go` (tier quotes, catalogue views), `tokens.go` (the engine and the port),
`tokens_store.go`, `tokens_tiers.go` (tiers, grants, the grant job), `tokens_jobs.go` (expiry, notices, sweeper, metering from
events), `tokens_rollover.go` (plan token rollover, D-1131), `tokens_packs.go`, `tokens_pack_refund.go` and `businessdays.go`
(the 3-business-day refund of an untouched pack, D-1133), `tiers_sale.go` (product tiers on sale, D-1130), `tokens_http.go`,
`tokens_actions.go`, `tokens_revenue.go`; migrations `0072_action_tokens.sql`, `0073_pricing_approved.sql`.

**What a token is (D-587).** A prepayment for Owletly's own services only: not money, not stored value, not transferable
between workspaces, not redeemable for cash, never used to pay a merchant, a shopper or a third party. The catalogue's
`buckets.transferable` and `cash_redeemable` must stay false (a catalogue saying otherwise is invalid). Metering records action
codes, counts and opaque ids only, never message content, a phone number or shopper data (D-746); usage data is not used for AI
training or shared across workspaces.

#### 3.14.1 The catalogue (setting `pricing`, global)

The default is `kb/product/pricing-v2.json`, embedded as `pricing_v2.json` (`TestPricingV2MatchesKB` keeps the copy equal to the
KB file: copy the KB file over it when the analyst changes it). Its `status` is **`approved`** (`approved_by` the founders,
`approved_on` 2026-12-11); an operator's price edit makes it a `proposal` again unless the same save records the founders'
approval (ops.md §9.1). Migration 0073 removed every `pricing` override stored in a billing settings layer before the approval
(`billing.supersede_pricing_overrides()`: the removed value is kept in the audit log, action
`billing.settings.pricing_superseded`), so the approved default applies; an operator re-applies an edit deliberately. Read-time rules (`pricingErr`, 503 `billing_settings_invalid` on the token endpoints,
pack checkout and tier quotes only — **v1 billing never depends on the v2 catalogue**, so a v2 mistake or a v1 module an operator
removes never stops a renewal; health is `degraded` with `pricing_invalid`): every tier, pack and bundle priced in every
catalogue currency; free and Pay-as-you-go tiers have no fee; Free start tokens only on a free tier, monthly tokens only on a
plan; bundles of plan tiers never dearer than their tiers; entitlements are v1 catalogue modules; price examples name known
actions; at most one free and one Pay-as-you-go tier per product; tokens never transferable or cash-redeemable;
`buckets.plan_rollover.cap_months` 1..12 when enabled; `refunds.unused_pack_refund_business_days` 0..30; `refunds.weekend_days`
real days, never a whole week; `refunds.public_holidays` real dates; a **plan whose
token costs more than the biggest pack's** is invalid when it sells nothing else (same modules, features, limits and seats as its
product's Pay as you go), else a health warning (`catalog_warnings`: ERP, Connect and Live plans pay for features too; Keeper ≈
Tk 78 and Keeper Pro ≈ Tk 59 per 1,000 against the biggest pack's Tk 80).

Actions (`pricing.actions`): code, tokens per unit, `country_tokens` for channel actions (SMS BD 8 since the founders' fix of
2026-12-12 — an SMS costs Owletly Tk 0.31-0.64, so 5 tokens could lose money — AU 10, elsewhere 20; branded SMS BD 8, never
cheaper than an SMS;
WhatsApp update BD 6, AU 3, US 1, elsewhere 12; WhatsApp promotion BD 112, AU 16, US 6, elsewhere 29: Meta's 2026-10-01 rate +
25 % in each market's token, D-1135), `reserve` and `reserve_tokens`, `extra` (a call's minutes after the first two), `availability` (`coming_soon` actions — SMS,
branded SMS, confirmation calls, AI drafts — are **not metered** until they ship), `metered_only_without_feature` (`full_shield`
makes the full Shield check free; `live_unlimited` the live session), `supersedes` (2026-12-12: the cheaper action of a
**conversation pair** this one replaces for the same action id — `ai_chat` (15) supersedes `auto_reply` (3); validated: a
known action, one level, one dearer action per cheaper one, never cheaper in any country, no extra unit).

#### 3.14.2 Products and tiers of a workspace (`billing.workspace_tiers`)

One tier per product (Free start `free`, Pay as you go `payg`, `plan`, `add_on`). A workspace's tiers are **derived from its
subscription**. A workspace that **bought tiers** (§3.14.11) holds exactly its tier items (`tiersFromItems`: active, or ending
with the period; source `purchase`, or `pilot` inside its pilot window; owlERP's and owlEDU's Free start, and the Free start of a
product a held one needs, owlLIVE → owlKEEPER; a cancelled subscription only Free start tiers). A v1 subscription keeps its fee
and its module entitlements and is mapped (the migration of existing subscriptions, `deriveTiers`): v1 modules map to products (base, shield, pulse → owlERP; checkout, closer, play →
owlKEEPER; connect; live; try → owlXR; edu); a **paying** workspace (an active or dunning subscription with a price), a **pilot**
and the **alpha** hold the plan of each of their products (the cheapest plan entitling its modules; the alpha the dearest plan);
any other workspace (trial, free, cancelled) the products' Free start. Every workspace holds owlERP and owlEDU. Tiers are derived
on first use (`ensureTiers`), after every subscription payment while tokens are metered, and hourly by the grant job for new
workspaces, those whose subscription changed since their tiers were last derived (a re-derivation that changes nothing still
stamps the derived tiers' `updated_at`, so the set drains), those whose pilot window ended while they hold pilot tiers, and
every workspace whose plan period ended (re-derived before its next period starts: a plan the subscription no longer pays for
ends with its period; review 2026-12-11); `billing.migrate_to_tiers {tenant_id?, dry_run}` maps them on demand. A tier set
by an operator (`billing.set_tiers`) is never changed by the mapping; bought tiers follow their items. A product the workspace
held but its subscription no longer gives (a tier or module removed at the period end, a cancellation) **falls back to its Free
start tier** (`withDroppedProducts`, 2026-12-11: before, a dropped product kept its plan and its monthly tokens). Tiers are
**on sale** since the founders' approval (§3.14.11).

Grants (only while the workspace is metered, `tokens.mode` not `off`): a product started for the first time gets its Free start
tokens once (unique per workspace and product; 90 days); a plan gets its monthly tokens at each period start (one plan grant
per **product** and period, whatever tier; expiring with the period, except what rolls over once, §3.14.3; yearly plans also
grant monthly); a
plan upgraded within its period gets the prorated difference, rounded up, once per tier and period, and keeps its period; a
downgrade (or a move to a plan with as many tokens) inside a running period keeps the period's tokens and grants nothing: the new
plan's tokens start with the next period (review 2026-12-11: a downgrade used to grant the lower plan's allowance on top); alpha workspaces get 100,000 tokens a month (`tokens.alpha_monthly_tokens`, kind `alpha`, never invoiced,
expiring at the month's end, once per month). Tiers mapped while metering was off (the hourly job maps every workspace whatever
the mode) get what they owe on the workspace's first metered call (`grantOwed`): each product's Free start and the running
period's plan tokens, once (the unique keys above make it idempotent). The per-process cache of `ensureTiers` holds only until
the workspace's next plan period end, and a tier change drops it, so a period that rolled over while metering was paused is
granted by the first metered call after metering resumes, without a restart.

#### 3.14.3 Buckets, spending, expiry and the ledger

Tokens live in **buckets** (`billing.token_buckets`: source `free_start | grant | plan | pack`, tokens granted and left
(`CHECK >= 0`), value (the net amount paid, minor units, zero for free start, grants and plan tokens), deferred value left,
currency, holder and settlement account, expiry, invoice, grant kind, reason). Spending order (`buckets.consumption_order`): free
start → grants → plan → packs; inside each the bucket that expires first, then the oldest. Every movement is a row of the
**append-only ledger** (`billing.token_ledger`; triggers refuse UPDATE and DELETE for every role): `grant` (+), `consume` (−),
`reserve` / `release` (a hold, no bucket), `settle` (−), `expire` (−), `adjust` (− only: removals), `refund` (−), `debt` (the
shortfall of a started action, no bucket) and `would_refuse` (shadow). A debt is repaid in parts as tokens free up: each
repayment is a `consume` row of action `overdraft` with action id `<debt row id>:<repayment id>` (review 2026-12-11: a single key
per debt and bucket made a second partial repayment from the same bucket fail, and with it every later token operation of the
workspace, pack payments included). A bucket's `tokens_left` is always the sum of its rows (tests check it). Value recognised per
row is pro rata over what the bucket still holds (the deferred value kept is `floor(left after × value left / left before)`),
so a bucket's rows add up to its value exactly, also after a partial refund. Expiry (job `billing.tokens_expire`, hourly): Free start 90 days, plan tokens at the period end (after the rollover below), packs 365 days
(D-1132), ops grants as set (default `tokens.grant_expiry_days` 90); a paid bucket's remaining value becomes breakage.

**Plan token rollover** (founders' D-1131, Q-T2; `buckets.plan_rollover` {`enabled` true, `cap_months` 1}; `tokens_rollover.go`).
Exactly:

1. *When*: the expiry job reaches a plan bucket at the end of the plan period it was granted for. It first re-derives the
   workspace's tiers (as the grant job does), so a plan that ended with the period is seen as ended.
2. *What*: the unused tokens of that product's plan buckets of that period (the period's grant and any upgrade top-up) carry
   over when the workspace **still holds a plan tier of the product**; a plan that ended (cancelled, moved to Free start or Pay
   as you go, a lapsed pilot) carries nothing.
3. *How much*: at most `cap_months` × the monthly allowance of the plan held at that moment (`tokens_per_period` × quantity):
   Keeper 16,500, Keeper Pro 51,000; a plan moved down inside the period carries at most the lower plan's allowance. The rest
   expires (breakage when valued).
4. *Once*: the carried tokens go into one **rollover bucket** (source `plan`, marked by its dedupe key
   `rollover:<product>:<period start>`, no period of its own) that expires at the end of the following period (one month after
   the period it came from ended) and never rolls over again. Within the plan source it is spent **before** the new period's
   tokens (`sortSpending`).
5. *Ledger*: each source bucket gives its carried tokens with an `adjust` row of action `rollover` (no value); the rollover bucket
   has its `grant` row. The balance never jumps at the period end. A retried run carries nothing twice (unique dedupe key).
6. *Value — deferred revenue follows the tokens*: plan tokens carry no value while their period runs (the plan fee is the
   period's revenue). When the period was **paid** by an invoice line of the tier (a bought or renewed tier, §3.14.11), the
   carried tokens take the token share of that period's net fee: `net line amount × carried ÷ tokens granted for the period`
   (a yearly line counts for the share of its year the month covers), at most `carried × the biggest pack's net price per
   token`, in the invoice's currency, holder and settlement account. That value is booked as deferred revenue (the rollover
   bucket's grant row, `deferred_in_minor` in the revenue report) and recognised when the tokens are spent (usage) or expire
   (breakage). An unpaid period (the pilot before charging, the alpha, an operator's tier, a v1 module subscription) carries no
   value (promotional tokens).

The owner sees rolled-over buckets (`rollover: true`) and the rule in `GET /v1/billing/tokens` (`plan_rollover`, a note); the
`plan_tokens_unused` notice (3 days before the period end, over half unused) explains the carry-over, and `rollover_expiring`
warns 3 days before rolled-over tokens end.

#### 3.14.4 Metering: the port `contracts.Tokens`

| Method | Use |
|---|---|
| `Charge(tenant, {action, action_id, units, started?})` | a one-step action (a full Shield check, a live session) |
| `Reserve(tenant, {action, action_id, units, ttl?, hold_id?})` → `Settle(tenant, {action, action_id, units?, extra_units?, hold_action?, hold_id?})` / `Release(tenant, action, hold id)` | an action whose size is known at its end, that must not run half-way (broadcasts, calls) or that may not happen after all (a conversation's turn: held while the agent runs); a hold expires after `ttl` (default 6 h, at most 48 h) and the sweeper (`billing.tokens_reservations`, every 5 minutes) releases it. `hold_id` (2026-12-12): the reservation's own key when one action id is held more than once (a conversation, once per turn: `turn:<inbound>`); `hold_action` / `hold_id` on a settlement name the hold it frees when that is not `(action, action_id)` (the release row is the hold's) |
| `Balance(tenant)` | `available` (= left − held − debt, never below zero), `left`, `held`, `debt`, `allowance`, `low_at`, `low`, `empty` |

* **Idempotent** per `(tenant, action, action_id)`: a retry returns the first result (`replayed`) and never charges twice (ledger
  unique on `(tenant, kind, action, action_id, bucket)`); a `Settle` of an action already charged in one step under the same id
  replays that charge (an AI chat metered before closer held its chats, whose turn is retried). Every token operation of a workspace runs under a per-workspace advisory
  lock, then the buckets are locked `FOR UPDATE` in spending order: two parallel actions never spend one token (tested with
  parallel charges).
* **Conversation pair** (founders, 2026-12-12; `pricing.pair`, `store.conversationPaid`): a customer conversation (an action
  id of `auto_reply` / `ai_chat`) is charged at the **highest type used in it, never both**. Under the workspace lock every
  operation of the pair reads what the id was charged (consume, settle, debt and would_refuse rows of both actions; a hold's
  shadow refusal, reason `hold`, is not a charge): `ai_chat` for an id charged `auto_reply` holds and charges only the
  difference (15 − 3 = 12; its rows say `upgrade from auto_reply`); `auto_reply` for an id charged `ai_chat`, or either action
  for an id already charged that action, charges nothing (`replayed`) and frees the caller's hold. `TokenResult.billed` says
  what the conversation is billed as. Tested with 8 parallel upgrades and an auto-reply racing an AI chat (15 each, never 18).
* **Modes** (`tokens.mode`, default `off`; per workspace overridable by an operator): `off` nothing metered; `shadow` metered,
  shown and warned about, never refused (a refusal that enforce would make is a `would_refuse` row); `enforce` refuses with
  **422 `tokens_exhausted`** (`contracts.IsTokensExhausted`) and writes nothing. **No overdraft**, except that an action already
  started (`started: true`, a settle beyond its hold, a settle after its hold expired) completes: its shortfall (at most its own
  tokens) is a `debt` row, repaid first from the next tokens added.
* **Not metered** (`reason`): `mode_off`; `metering_paused` (flag `billing.tokens_metering` off, globally or per workspace);
  `unmetered_action` (the kill list `tokens.unmetered_actions`, or flag `billing.meter.<action>` off); `coming_soon`; `included`
  (the workspace's tiers list the action's `metered_only_without_feature`).
* **Fail open**: when billing itself fails (not a refusal, not an invalid call) the call answers `fail_open` without an error, the
  action proceeds and the charge is queued (job `billing.tokens_retry`, unique per action, applied as a started action); bounded by
  `tokens.daily_fail_open_cap` tokens per workspace and day (3,000, counted per process); beyond it enforce refuses. Callers also
  fail open on any error other than `tokens_exhausted`.

Where it is called (2026-12-11):

| Action | Caller | At zero (enforce) |
|---|---|---|
| `auto_reply` / `ai_chat` (one customer conversation) | closer (`closer/usage.go` `meterConversation` / `conversationFlags` / `settleConversation`, a few lines in `agent.go`; 2026-12-12): a conversation is one customer, up to 24 hours or 20 agent replies, action id `msg:<the inbound message that opened it>`. Before the agent runs, the turn holds under its own id (`turn:<inbound>`, 30 min) an `ai_chat` when the workspace allows the AI model (`llm_enabled`), else an `auto_reply`; in an open auto-reply conversation the upgrade's difference (only when the model may answer); nothing in an open AI chat. Once the reply is stored it is settled as the type it was: an AI model wrote it (the brain names the backend; `template`, closer's and core's own texts are not a model) → `ai_chat`, else `auto_reply` (the AI-chat hold is freed by the settlement). The reply that opens a conversation carries the flag `ai_chat` or `auto_reply`, the model's reply that upgrades one `ai_chat_upgrade`; the conversation API's `billed_type` says what the thread's latest conversation is billed as. `Release` when a person took the thread meanwhile (pre-empted: no reply, no charge; review 2026-12-11); a retried turn that finds its reply settles it. The merchant's sandbox is free. | a conversation already paid for keeps answering at its type (an open auto-reply conversation whose upgrade cannot be paid stays on templates); a new one the balance cannot pay as an AI chat is answered by templates as an auto-reply (the brain in `template` mode: no model is called); when even that cannot be paid, a fixed holding reply ("a member of our team will reply") flagged `tokens_exhausted` and the thread handed to a person (`handoff`, detail `tokens_exhausted`); no quick reply is chosen automatically |
| `shield_full_check` | billing consumes `shield.assessment.completed` (`tokens_jobs.go` `onShieldAssessed`; review 2026-12-11): only an assessment that **routed** the order (decision `voice_confirm` or `advance_fee`: the full check's verification routing or advance-fee gate) of a workspace whose tiers sell the full check per order (`full_shield_per_check`, Pay as you go) is metered, **once per order** (action id `order:<order id>`: an amended or re-assessed order is not charged again); an order approved at once (the basic check), Free start tiers and plans with `full_shield` cost nothing; the demo seed's are skipped | the check already ran and the order is never blocked: a refused charge leaves it unmetered (no debt). A basic-only fallback (Shield skipping its routing for Free start or at zero) is not built: Shield has one scoring path (§12, a founders' question) |
| `whatsapp_marketing` | closer broadcasts with a WhatsApp template (`closer/usage.go`): `Reserve` one promotion per recipient before the first message (action id `broadcast:<id>`, 24 h), `Settle` the templates delivered when it finishes or is cancelled (`Release` when none) | the broadcast does not start (status `failed`, `tokens_exhausted`): never half-sent |
| `whatsapp_utility` (`whatsapp_marketing` when the purpose is marketing) | closer, every WhatsApp **template** sent outside a broadcast (order updates, a person's template outside the 24-hour window, a template another module sends through the Messenger port; `closer/usage.go` `templateAction`, two lines in `deliver.go` `transmit`): `Reserve` one before it goes out (action id `msg:<message id>`, 1 h), `Settle` when the provider accepts it, `Release` when it refuses. Replies inside the window, Messenger, Instagram and the sandbox are free. | the template pauses: the message is stored `failed` with `tokens_exhausted`, a person's send answers **422 `tokens_exhausted`**, an order update is not retried (the order itself is untouched); replies inside the window continue |
| `confirmation_call` (+ `call_extra_minute`) | shield, each voice-call attempt (`shield/usage.go`, call sites in `voice.go`): `Reserve` before the call is placed (action id `call:<order id>:<attempt>`, never the phone; 2 h), `Settle` when it ends **answered** (confirmed, declined or inconclusive: one call of up to 2 minutes plus one `call_extra_minute` per started minute after that), `Release` when unanswered, busy or failed (free). Today `coming_soon` (no licensed trunk, CF-11): the calls run and nothing is metered until the catalogue makes it available. | the call pauses: no call is placed and the order goes to the **manual call queue** (manual review, reason "no action tokens left for the confirmation call: call the customer yourself…"); the order is never cancelled |
| `live_session` | billing consumes `live.session.started` (`tokens_jobs.go` `onLiveStarted`, action id `live:<session id>`): tiers with `live_unlimited` are not metered; the workspace's **first metered session of a calendar month (UTC) is free** (recorded as a settled reservation of zero tokens); any other is charged as a started action | a running session is never stopped: the shortfall is a `debt`. Refusing a *new* session at zero needs owlLIVE to `Reserve` before it starts (§12) |
| `sms`, `sms_branded`, `ai_draft` | `coming_soon`: no shopper SMS sender and no AI draft writer exist yet (Owletly's own SMS to the team is never metered); the port is ready for them (§12) | as `pricing.actions[].at_zero` |

**Order taking, checkout pages, order import, stock sync and the basic fraud check are never metered** and never call the port.

#### 3.14.5 Packs (`POST /v1/billing/tokens/packs/{code}/checkout`, owner)

A pack is an invoice of the new kind **`tokens`** on the workspace's rail, issued by "Lumetrix · Owletly team", tax-inclusive
(BD VAT 5 %, AU GST 10 %, exports GST-free; strict like a purchase: a held consumer abroad is refused), one line with the pack's
tokens. Paid by **bKash or Nagad** in Bangladesh (Nagad only for Owletly's own billing, D-1123) and by card elsewhere (a one-off
Stripe payment, not a subscription); the payer chooses with `provider`. A second checkout of the same pack at the same price
reuses the open invoice; unpaid ones are voided after `checkout_invoice_ttl_days` without dunning. When the invoice is paid the
pack's bucket starts (once per invoice): its tokens, valid 365 days, valued at the invoice's net amount, in the settlement
account that took the money; the owner is told (`tokens_added`). A pack never changes the subscription. Packs are **on sale only
while the workspace's tokens are metered** (422 `tokens_not_metered`: mode `off` or the kill switch) and, when billing takes real
money (`liveMoney`), **only at approved prices** (422 `pricing_not_approved` while `pricing.status` is `proposal`); the same gate
refuses paying an open pack invoice (`POST /v1/billing/invoices/{id}/pay`). Since the founders' approval (D-1130) the gate
refuses only after an operator's unapproved price edit; **the alpha and the pilot still charge nothing for plans** (the
admin-only `alpha` plan never buys; `catalog.pilot.charging` stays off, CF-24) and test mode moves only sandbox money. Pilot
workspaces pay packs at **list price** (D-1136). A **refund** of a pack (`billing.record_refund` on its
invoice, a credit note) follows the amount refunded (review 2026-12-11): the credit note's net amount buys back
`floor(net × tokens granted / value)` tokens (at most what is left) and reverses that much deferred revenue; any part beyond the
tokens' unspent value (tokens already spent, a pack already expired or emptied) is a `refund` row of action `revenue_reversal`
(no tokens) that reverses revenue already recognised. Tokens already spent stay spent; several partial refunds each take their
share; the bucket closes (`refunded`) when no token is left.

**Refund of an untouched pack on request** (founders' D-1133, Q-T4: 3 business days, the proposal said 7;
`tokens_pack_refund.go`, `businessdays.go`). `POST /v1/billing/tokens/buckets/{id}/refund {reason?}` (owner; or ops action
`billing.refund_pack {bucket_id, reason}` for an operator acting on the owner's written request, same rule):

* *Untouched*: the pack bucket is open, unexpired, its tokens left equal the tokens bought and its ledger holds nothing but its
  grant (no spend, adjustment, expiry or refund); else 422 `pack_used`. The invoice is paid, not refunded and has no refund on
  its way (409 `pack_refund_requested`); an invoice paid net of VAT withheld at source is refunded by support with the adviser
  (422 `vds_refund_manual`).
* *Window* (`refunds.unused_pack_refund_business_days` 3): counted in the workspace's **local calendar days** (its time zone,
  Asia/Dhaka in Bangladesh). The purchase day (the day the invoice was paid) is day 0 and never counts; from the next day each
  **business day** counts once — a day that is not a weekend day of the workspace's country (`refunds.weekend_days`: Bangladesh
  Friday and Saturday, so **Sunday to Thursday**; every other country Saturday and Sunday, **Monday to Friday**) and not one of
  its public holidays (`refunds.public_holidays`, an operator-kept calendar per country, `YYYY-MM-DD`; empty by default, so only
  weekends are skipped until an operator fills it). The request is in time until the **end of the third business day** (local
  midnight after it, exclusive); else 422 `refund_window_passed` (meta `deadline` and, since 2026-12-19, `business_days`;
  its message and the `GET /v1/billing/tokens` note say "1 business day" for a one-day window, `businessDaysText`,
  BUG-0983). Example: paid Thursday in Dhaka → Sunday,
  Monday, Tuesday → in time until Tuesday 23:59:59 Dhaka; paid Friday → the same. The console's refusal names the
  catalogue's window from the refusal's `business_days`, else the view's `pack_refund_business_days` ("The 5 business
  days to ask …"), never a number written into the code (BUG-1055, 2026-12-18; `packRefundWindowPassedText`).
* *Effect*, in one transaction: the pack's tokens leave the balance at once (a `refund` row reversing all its deferred revenue;
  the bucket closes `refunded`), and Owletly records the refund it owes (`billing.payment_refunds`, reason **`pack_unused`**,
  the invoice's full amount, the paying provider and payment). Job `billing.refund` executes it on the provider: bKash and
  Stripe by API; Nagad has no refund API, so the refund waits as `manual_required` until an operator refunds in the Nagad panel
  and records it (`billing.resolve_refund`, resolution `refunded`). When the money is back the refund is recorded as a **credit
  note** against the pack invoice (tax credit; Mushak-6.7 in Bangladesh); its pack reversal finds the bucket already closed and
  moves nothing twice. The owner is told (`refund_due`, then `refund_done`).
* The workspace's view marks each pack still refundable with `refundable_until`. Any other refund of unused tokens happens only
  where the law requires it (an operator's `billing.record_refund`) or for a duplicate payment (§3.12).

#### 3.14.6 Notices

In-app (billing notices) and email (notify's `generic_alert`, best effort), never charged, setting `tokens.notify`:
`tokens_low` when the balance falls below `max(tokens.low_percent of the allowance (this period's plan tokens plus valid packs),
tokens.low_floor_tokens)` (20 %, 1,500 ≈ 100 AI chats), `tokens_empty` at zero (both at once when a charge crosses, and hourly
by `billing.tokens_low_check`, once per level and newest bucket), `pack_expiring` 14 days before, `plan_tokens_unused` 3 days
before a period ends with over half unused (once per bucket); `tokens_added` when a pack is paid. Events `billing.tokens.low` /
`.empty` go with the notices; `billing.tokens.granted` with every bucket, `billing.tokens.expired` with every expiry.

#### 3.14.7 Owletly's own accounts (revenue report)

`RevenueReport.tokens` (contract addition): per holder × settlement account × currency, from the ledger's value column —
`deferred_in_minor` (packs paid in the period, net of tax: deferred revenue), `usage_revenue_minor` (recognised as tokens were
spent, at the spending bucket's value per token), `breakage_minor` (paid tokens expired), `refunded_minor` (deferred revenue
reversed by refunds: the tokens they bought back), `revenue_reversed_minor` (revenue already recognised that refunds returned:
the part of a refund beyond its tokens' unspent value; net token revenue = usage + breakage − revenue reversed),
`liability_minor` (deferred revenue still held at the period end), and token counts; `promotional`: free
start, grants and plan tokens granted in the period (no value, no revenue); a **rollover** of a paid plan period books its token
share of the plan fee as deferred revenue (§3.14.3), recognised as usage or breakage. Tax is charged when tokens are bought; spending them
is not a taxable event (CF-T2). Closed months (§3.13) do not include the token figures yet.

#### 3.14.8 Ops (reason required, audited)

`billing.grant_tokens {tokens, kind, reason, expires_at?}` (kinds goodwill | compensation | alpha | pilot | correction; zero
value; when the grant plus the operators' other grants to the workspace in the last 24 hours exceed
`pricing.ops.grant.second_approver_above_tokens` (50,000), so a grant split into pieces too, it waits for a **second operator**:
`billing.approve_token_grant {request_id, decision, note?}` refuses the requester, 403 `second_approver_required`;
`billing.list_token_grants`), `billing.refund_pack {bucket_id, reason}` (dangerous; the owner's request for an untouched pack within 3 business days, §3.14.5),
`billing.adjust_tokens {bucket_id, tokens, reason}` (dangerous; **removals only**: `tokens` is
negative (schema maximum −1; review 2026-12-11: a positive adjustment added up to 10,000,000 tokens without a second operator),
tokens are added by a grant; a zero-value bucket only — a paid pack is refunded, 422 `bucket_has_value`; never below zero, 422
`below_zero`), `billing.set_tiers {tiers, reason}` (one per
product, 422 `one_tier_per_product`), `billing.migrate_to_tiers {tenant_id?, dry_run?}`, `billing.token_statement {from?, to?,
limit?}`. Audit actions: `billing.tokens.granted`, `.grant_requested`, `.grant_approved`, `.grant_rejected`, `.adjusted`,
`.tier_changed`, `.tiers_set`, `.pack_ordered`, `.pack_paid`, `.pack_refunded`, `.pack_refund_requested`, `.rolled_over`;
`billing.subscription.tiers_scheduled`, `.tiers_changed`; `billing.settings.pricing_superseded` (migration 0073).

#### 3.14.9 API, quotes and the public catalogue

`GET /v1/billing/tokens` (read roles: owner, admin, accountant): mode, balance, currency, catalogue status, tiers held, buckets
(rolled-over ones `rollover: true`; untouched packs still refundable with `refundable_until`), the last 30 days by action, packs
priced in the workspace's currency, the spending order and expiry rules, `plan_rollover` and `pack_refund_business_days`.
`POST /v1/billing/tokens/buckets/{id}/refund` (owner): the refund of an untouched pack (§3.14.5).
`GET /v1/billing/tokens/usage?from=&to=` (per action and day in the workspace's time zone; default the 30 days to the end of
today; at most 366 days; a customer conversation counts once, under what it is billed as: the auto-reply rows of a conversation
upgraded to an AI chat are the AI chat's, the upgrade's rows add tokens without counting it again, a turn's hold refusal is not
counted), `GET /v1/billing/tokens/statement?from=&to=&limit=` (ledger rows and balance; a conversation's rows carry `billed`,
`auto_reply` or `ai_chat`, the highest type charged for its action id, and the row that charged an upgrade's difference
`upgrade: true`, so billing history labels each conversation "Auto-reply" or "AI chat"; also ops' `billing.token_statement`). The workspace's own
views (the tokens view's buckets and the statement) name **"Owletly team"** as the actor of an operator's grant, correction or
refund, and show a neutral reason ("granted by the Owletly team (compensation)", "corrected by the Owletly team"); system
actors show as `system`. The operator's identity and internal reason stay in ops (`billing.token_statement`) and the audit log
(review 2026-12-11). `POST /v1/billing/quote`
and `GET|POST /public/v1/billing/quote` accept `tiers` (with `extra_seats`, `outlets`): the selection priced like an invoice
(bundle, pilot, tax), with `tiers` = {products, tokens per period, Free start tokens, seats (the highest tier's plus extra seats),
features, modules, `purchasable` true while the catalogue is approved}; errors 400 unknown tier, 422 `one_tier_per_product`,
`module_not_available` (POS), `tier_requires`, `currency_not_offered`. The catalogues (`GET /v1/billing/catalog`,
`/public/v1/billing/catalog`) add `pricing_status`, `token` (with the token rules the pricing page states:
`plan_rollover` {`enabled`, `cap_months`} and `pack_refund_business_days`, from `buckets.plan_rollover` and
`refunds.unused_pack_refund_business_days`; N-11), `actions` (tokens for the country, `price_minor` at the smallest
pack rounded half to even to whole minor units, and the exact `price_per_1000_minor`, the price of 1,000 such actions: abroad
a few tokens cost a fraction of a cent, e.g. an auto-reply US$0.018 = `price_minor` 2, `price_per_1000_minor` 1800; N-10),
`products` with their `tiers`, `packs`, `tier_bundles`, `never_metered` and, for a workspace, `current_tiers`.

#### 3.14.10 Settings

`tokens` {`mode` off | shadow | enforce (off), `low_percent` (20), `low_floor_tokens` (1500), `notify` (true),
`unmetered_actions` ([]), `daily_fail_open_cap` (3000), `alpha_monthly_tokens` (100000), `grant_expiry_days` (90)}: operators
may override it per workspace (e.g. shadow for the alpha, enforce for one pilot). `pricing` (global only): the v2 catalogue.

#### 3.14.11 Product tiers on sale (founders' D-1130, 2026-12-11; `tiers_sale.go`)

`POST /v1/billing/subscription/modules {modules: [], tiers, extra_seats?, outlets?, interval?, provider?}` (owner) **buys**
product tiers through the modular envelope (§3.11): the subscription's plan stays `modules`; its **items carry the tiers**, one
item per tier with code **`tier_<tier>`** (the prefix keeps item, invoice-line and card-subscription codes unambiguous: `connect`
and `live` are both a v1 module and a tier), an add-on with its `quantity` (extra seats, POS outlets; migration 0073 adds
`subscription_items.quantity`); its invoices one line per tier (`units` for an add-on bought in a number); rail, period, renewal
invoices, dunning, refunds and the card subscription run unchanged. Prices come from the v2 catalogue (`priceOf` prices tier
items with `quoteTiers`, the pilot discount included), never from the v1 module prices. A selection holds tiers or v1 modules,
not both (422 `tiers_and_modules`).

* *Buying* (no running paid selection: a trial, the free plan, a cancelled workspace): a `subscribe` invoice with every billed
  tier (a Pay-as-you-go tier at no cost travels with it, so paying starts exactly the selection), paid by bKash or Nagad in
  Bangladesh or by card elsewhere (a Stripe subscription priced at the selection, its codes with quantities in
  `owletly_modules`, e.g. `tier_keeper,tier_extra_seat*3`); the tiers start when it is paid. Nothing to pay (Pay as you go only,
  or the pilot before charging) starts at once.
* *During a paid period* ("like Claude's", P2-09): a selection that costs **more** starts at once with the prorated difference (an
  `upgrade` invoice whose lines are the whole new selection, the charge on the new or changed tiers; on payment the items become
  exactly the selection, and the plan tokens get the prorated top-up); one that costs the **same or less** starts with the next
  period (held tiers not wanted `removing`, new ones `scheduled`; fewer extra seats or outlets apply at once, billed less from
  the next period). A paid v1 module selection or a paying ladder plan moves to tiers at the end of its period.
* *Entitlements*: the tiers' modules (owlERP's and owlEDU's Free start always), **seats = the highest tier's seats plus extra
  seats** (D-1134, never summed across products; warned about, never enforced, D-1315), the tiers' other limits (the highest).
* *Guards kept*: the alpha (admin-only plan) never buys (409 `plan_managed_by_owletly`) and charges nothing; the pilot is free
  while `catalog.pilot.charging` is off (CF-24) and then pays 50 % of the plan fee for 6 months (D-1136; packs at list price);
  test mode moves only sandbox money; an unapproved price edit stops the sale (422 `tiers_not_on_sale`). Bangladeshi workspaces
  pay tiers with bKash or Nagad (422 `tiers_by_card_not_offered`; the card contingency sells v1 modules only).
* The v1 module selection stays available for existing module subscribers; retiring it from the console is a console change
  (pricing.md §9).

**The autopilot's terms** (2026-12-25, D-1681, public beta task C10; [ADR-0030](../../adr/0030-agent-runtime-and-owner-policies.md)
§8, [pilot.md](pilot.md) §12). The catalogue's `autopilot` block (`AutopilotTerms`, required: the default carries it and a
stored override keeps it through the layer merge unless it deletes it with a null, which validation refuses) says: `tokens_per_action` 0 (the autopilot meters nothing of its own; a command it runs keeps its own cost,
ADR-0027 §2), `approvals_inbox: every_plan`, and `act_tiers` `erp` and `erp_pro`, the plan tiers that list the feature
`act_feature`, fixed to `autopilot_act` (`AutopilotActFeature`; "Autopilot that acts on its own, within your rules" on the
pricing page and the console). The
autopilot's own work is listed under `never_metered`, and ERP Pro's former feature line `approvals` is gone (the inbox is on
every plan). Validation refuses a token per action, an inbox on fewer plans, an act tier that is not an owlERP plan tier or
does not list the feature, `act_tiers` other than exactly `erp` and `erp_pro` (`AutopilotActTiers()`: a stored override
can neither narrow nor widen them, C9 review), another act feature, the feature on a tier that may not act, a catalogue
without the block, and any action `metered_by: pilot` (`TestAutopilotTermsD1681`). The tiers listing `autopilot_act` are
checked against `AutopilotActTiers()` whether or not the block is there, so an override that deletes the block cannot sell
`act` on Keeper or Pay as you go, nor drop it from ERP (`TestAutopilotTermsOverride`). An invalid catalogue is never served
(503 `billing_settings_invalid`; the public catalogue leaves its token part out). pilot gates `act` on
the owlERP tier `ProductTiers` reports, and `TestAutopilotActTiersAgree` (modules/all) keeps `AutopilotActTiers()` and
pilot's tiers equal, so no catalogue billing accepts can show other tiers than the ones pilot lets act. No price changed.

### 3.15 Documents: the Mushak-6.3 PDF (E13, 2026-12-23)

Every Owletly-collected invoice issued under the Bangladesh regime (the bKash / Nagad rail; never a provider invoice,
which has Stripe's own PDF, nor the card contingency's international invoices) is rendered to the NBR's form
**Mushak-6.3** as a PDF in both label languages (`mushak.go`; the renderer is `internal/platform/pdf` with its `mushak`
layout package, pure Go, Bengali shaped by `go-text/typesetting` into embedded subset Noto fonts under the SIL OFL 1.1;
[tax.md](../../runbooks/tax.md) §13). The document prints the invoice's **tax snapshot as issued** — seller (Lumetrix's
legal name, registered address, the BIN under the regime's label, ABN and e-mail as extra lines, the collection agent's
line when recorded; ADR-0028), buyer as declared, one row per line with its net value, VAT rate and amount, the service
code (`S099.10` on `VAT5`, blank otherwise), totals, VAT withheld at source and the amount payable, payment / void state
and the adviser line from `verified_by_adviser` — and never recomputes it (D-1678).

* **Job `billing.document`** is queued with `EnqueueTx` in the issuing transaction (`issueLines`; unique per invoice)
  and renders `bn` and `en` into `billing.invoice_documents` (0077: `(tenant_id, invoice_id, lang)`, bytea, `size_bytes
  ≤ 2 MiB`, sha256, RLS). The bytes live in the database like notify's screenshots: the stack has no object store
  (ADR-0026), a document is tens of kilobytes with subset fonts, and the backup covers it with its invoice. The job
  sends nothing: the links were e-mailed with the invoice (below) and render on demand until it has run.
* **E-mailed:** `issueLines` fills `document_url` / `document_urls` on the invoice before publishing
  `billing.invoice.issued` (`InvoiceEvent.DocumentURL`, `DocumentURLs`; the issued event only), and notify's `onBilling`
  prints both links in the `billing_invoice_issued` e-mail (`{{if .document_url}}` block, English and Bangla). No
  second notice; the unit column is in the document's language (`lineUnit`: সেবা / একক / প্যাক).
* **Links:** `decorate` adds `document_url` (English) and `document_urls` (`bn`, `en`) to every invoice response: signed
  public links `GET /public/v1/billing/document/{token}?lang=` of token kind `doc` (token.go: tenant and invoice in the
  claims, MAC checked before any read, `OWLETLY_LINK_SECRET` with rotation), valid seven years from issue; a link used
  before the job ran renders the document on the spot and stores it. Signed-in readers have `GET
  /v1/billing/invoices/{id}/document?lang=` (`billing.read` + owner / admin / accountant; RLS scopes it). Responses are
  `application/pdf`, `Content-Disposition: attachment; filename="<number>-<lang>.pdf"`, `Cache-Control: private,
  no-store`, no referrer. A forged, expired, wrong-kind or unknown link is the same 404; the platform rate-limits the
  public routes per IP. The console's invoice page has **Download PDF** and **বাংলা PDF** (`document_urls.bn`).
* **Books** reuses the renderer for a merchant's customer documents behind the Bangladesh pack
  (`GET /v1/books/invoices/{id}/print?lang=`, `books/print.go`), from the document's `tax_document` block.
* **Not yet:** the PDF reaches the owners as its signed links, not as a MIME attachment (`messaging.Email` has text and
  HTML only; the links are MAC-checked, kind-bound and rate limited, and the invoice page keeps the buttons); credit
  notes have no Mushak-6.7 PDF; a books document has no buyer address to print (books domain).
* Tests: `platform/pdf` unit tests (ActualText round trip in reading order, Bengali shaping, font subset validity and
  metrics, byte-identical re-renders, wrapping); `platform/pdf/mushak` golden files (text extraction, bn and en), size
  cap, page footers and repeated table headers on a 120-line document; `mushak_integration_test.go` (job, storage, the
  links on the issued event, RLS, token forgery / expiry / kind, on-demand render, idempotence, snapshot mapping, Bangla
  units); notify's `TestConnectAlertsReachOwnersOnceWithPreferences` (the links in the invoice e-mail);
  `books/print_integration_test.go`.

## 4. Data (schema `billing`)

| Table | Notes |
|---|---|
| `subscriptions` | one per tenant (`UNIQUE (tenant_id)`): plan, pending plan, rail, collection, status, currency, amount, interval, period, trial end, cancel flag, provider customer / subscription ids, checkout ref, `past_due_since`, `grace_until` (ops extension), `suspended_at`, `suspended_by_billing`, `version` (optimistic concurrency) |
| `invoices` | number (unique), kind, plan, period, lines (jsonb), amount + currency, status, issued / due / paid / voided, legal issuer (jsonb), provider, provider invoice id (unique per provider), current attempt + attempts + provider page URL / expiry, payment ref |
| `dunning_events` | what the sweep did; `UNIQUE (tenant_id, dedupe_key)` makes every step happen once |
| `notifications` | owner notices for the console (recipients = owner user ids from `contracts.Workspace.Owners`; no email infrastructure yet) |
| `webhook_events` | verified provider events processed; `UNIQUE (provider, event_id)` (dedupe across tenants) |
| `invoice_sequences` | `(prefix, year) → last_value`; platform-level counter, **no tenant_id and no RLS** (it holds no tenant data); also the credit-note sequences (`…-CN`) |
| `invoice_documents` (0077) | the rendered Mushak-6.3 PDF per `(tenant_id, invoice_id, lang)`: `content_type`, `size_bytes` (≤ 2 MiB), `sha256`, `data` (bytea), `rendered_at`; RLS; §3.15 |
| `invoices` (0003 columns) | `net_minor` (NULL = legacy), `tax_minor`, `tax_status` (legacy \| computed \| not_registered \| unconfigured \| provider), `tax_regime`, `tax_country`, `customer_country`, `tax_code`, `tax_rate_bps`, `tax_inclusive`, `tax` (snapshot jsonb), `vds_withheld_minor`, `vds_status`, `vds_certificate`, `vds_certificate_date`; CHECKs: net + tax = amount, withheld ≤ tax, received ⇒ certificate |
| `credit_notes` | refunds: number (unique), invoice, rail, currency, amount = net + tax, reason, reference (unique per invoice), refunded_at, tax effect jsonb, created_by; tenant table, forced RLS |
| `tax_profiles` | one per tenant: legal name, address, tax id, business status, withholding entity, Australian establishment, declared / operator-reviewed at, note |
| `fx_rates` | platform FX table (`from`, `to`, `rate numeric(18,8)`, `as_of`, `source`, `note`, `created_by`); `UNIQUE (from, to, as_of)`; platform-level, no tenant data, no RLS |
| `provider_tax_rates` | `(provider, mode, key) → provider_id` (Stripe `txr_…`); platform-level, no tenant data, no RLS |
| `subscriptions.contingency` (0004, 2026-12-03) | `'bd_card'` for a Bangladeshi workspace on the card rail through the contingency (§3.10), else NULL; partial index for ops' count |
| `subscription_items` (0006, 2026-12-07) | the modules of a modular subscription: code, status (`active`, `removing` + `remove_at`, `scheduled`), list price per interval when added, currency, source (checkout, upgrade, migration, operator, provider); `UNIQUE (tenant_id, code)`; tenant table, forced RLS. **0073 (2026-12-11):** `quantity` (1..1000, default 1) of an add-on bought in a number; items also carry bought product tiers (code `tier_<tier>`, §3.14.11) |
| `subscriptions` (0006) | `opted_out text[]` (free modules switched off), `pilot_until`, `checkout_session_id`, `checkout_url`, `checkout_expires_at`, `checkout_amount_minor` (the open checkout reused, BUG-0571) |
| `invoices.kind` (0006) | + `upgrade` (prorated charge of added modules) |
| `payment_refunds` (0006) | money owed back (§3.12): reason, provider, payment reference (unique per tenant and provider), amount, status (pending, refunded, manual_required, credit_requested, failed), provider refund id, written request reference; tenant table, forced RLS. **0032 (2026-12-08):** `provider_payment_id` — the provider's id of the payment to refund when it differs from the reference (bKash paymentID vs trxID); NULL = refund by `payment_ref`. **0073 (2026-12-11):** reason `pack_unused` (an untouched token pack refunded on request, §3.14.5). **0075 (2026-12-18, BUG-1002):** `sending_since` — the claim of a provider call under way or ended without its outcome recorded (§3.12) |
| `fx_proposals` (0006) | month-end rates proposed for review (§3.13): month, pair, rate, as_of, source and source detail, status, reviewer; platform-level, no tenant data, no RLS |
| `revenue_months` (0006) | closed months: reporting currency, totals per holder and account, rates used, who closed it; platform aggregates, no RLS |
| `workspace_tiers` (0072, 2026-12-11) | the v2 tier a workspace holds of each product (one per product): tier, kind, quantity, source (default, migration, operator, purchase, pilot, alpha), the plan's token period; tenant table, forced RLS (§3.14.2) |
| `token_buckets` (0072) | one per grant of action tokens: source, product, tier, pack, period, tokens granted / left (≥ 0), value and deferred value left (net of tax), currency, holder, account, expiry, invoice, grant kind, reason, dedupe key, state (open, expired, refunded); unique free start per product, plan per tier and period, pack per invoice; tenant table, forced RLS (§3.14.3) |
| `token_ledger` (0072) | **append-only** (triggers refuse UPDATE and DELETE): grant, consume, reserve, settle, release, expire, adjust, refund, debt, would_refuse rows with tokens (signed), value, currency, source, mode, actor, reason; unique on (tenant, kind, action, action id, bucket); action codes and opaque ids only (D-746); tenant table, forced RLS |
| `token_reservations` (0072) | holds of reserve / settle actions: action, action id (unique per workspace), units, tokens, mode, state (held, settled, released, expired), expiry; tenant table, forced RLS |
| `token_grant_requests` (0072) | ops grants waiting for a second approver: tokens, kind, reason, status, requested / decided by and at, the bucket created; tenant table, forced RLS |
| `invoices.kind` (0072) | + `tokens` (a token pack; §3.14.5); `lines[].tokens` (JSON) the tokens a pack line buys |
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
| GET | `/subscription` | summary + rail, collection, issuer, next invoice, open invoice, **banner** (`state`, severity, message, pay URL, due / suspend dates), entitlements, notices, `provider_mode` (TEST badge), `has_provider_subscription` (a card plan is bought and Stripe renews it: during a trial the status stays `trialing` and the banner stays `trial` with "your card plan starts then", never `trial_ending` / "Choose a plan"; BUG-0462, 2026-12-12; once the card plan is cancelled the banner is `cancel_scheduled`, like any trial cancelled at its end date, BUG-0495). Starts the trial when the workspace has no subscription. |
| GET | `/plans` | catalog priced in the billing currency (`current`, `pending`, `placeholder`) |
| GET | `/invoices/{id}/document?lang=bn\|en` | the invoice's Mushak-6.3 PDF (Bangladesh invoices; 404 otherwise), §3.15; the public twin is `GET /public/v1/billing/document/{token}?lang=` |
| POST | `/subscription/checkout` `{plan_code, provider?}` | → `{subscription, invoice?, next_action, scheduled}` (bKash / Nagad pay page — `provider` is the payer's choice, §3.9 — / Stripe Checkout URL, or a scheduled change) |
| POST | `/subscription/change-plan` `{plan_code, provider?}` | same rules (§3.2, §6.2) |
| POST | `/subscription/cancel` · `/subscription/resume` | at period end · undo (Stripe: in place, `next_action` none; the portal only for a provider without `SubscriptionResumer`) |
| POST | `/portal` | Stripe customer portal URL (422 `portal_not_available` on the bKash rail) |
| GET | `/invoices` · `/invoices/{id}` | paged, newest first; open invoices carry `pay_url` |
| POST | `/invoices/{id}/pay` `{provider?}` (or `?provider=`) | → `{invoice, next_action}` (Bangladesh: bkash or nagad, §3.9; Stripe-collected invoices: the portal) |
| GET | `/notifications[?all=true]` · POST `/notifications/{id}/dismiss` | owner notices |
| GET | `/dunning` | dunning record |
| GET | `/tax-profile` | buyer details and declarations + `id_label`, `asks`, `missing`, `notes` (UI copy) for the workspace's market |
| PUT | `/tax-profile` | (owner) merge buyer details / declarations; audited; a declaration change clears an operator review |
| POST | `/invoices/{id}/vds-certificate` `{certificate_number, certificate_date}` | (owner) record the Mushak-6.6 certificate (422 `vds_not_applicable`) |
| GET | `/catalog` | (read roles) the module catalogue in the workspace's currency with its tax label and the workspace's modules (`current`, item `status`; on a ladder plan or trial, `current` = the plan entitles every platform module the catalogue module switches on), switched-off free modules, pilot (0.3) |
| POST | `/quote` `{modules, switch_off?, interval?, provider?}` or `{tiers, extra_seats?, outlets?, interval?}` (v2 tiers, §3.14.9) | (read roles) the selection priced with this workspace's tax and a preview of the change (§3.11.2); `provider: "stripe"` while the card contingency is offered → the card quote (USD, the international issuer, the export tax; §3.10) |
| POST | `/subscription/modules` `{modules, switch_off?, interval?, provider?, tax_profile?}` | (owner) choose the modules (§3.11.2) → `{subscription, quote, change, invoice?, next_action}` |
| GET | `/refunds` | (read roles) refunds Owletly owes or made to this workspace (§3.12) |
| GET | `/usage` | (read roles) each limit's use this month (seats, locations and POS outlets now), its limit and state; warned about, never enforced (§3.11.8) |
| GET | `/tokens` | (read roles) the action-token balance, tiers, buckets, the last 30 days by action and the packs (§3.14.9) |
| GET | `/tokens/usage?from=&to=` · `/tokens/statement?from=&to=&limit=` | (read roles) use per action and day · the ledger rows |
| POST | `/tokens/packs/{code}/checkout` `{provider?, tax_profile?}` | (owner) buy a token pack → `{pack, invoice, next_action}` (§3.14.5) |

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
* **The seller's legal line** (beta E15, 2026-12-23): the customer is created with `invoice_settings.footer` = "Owletly is a
  business name of <legal name>, ABN …" (`legal_footer.go`; the two templates are those of `brand/legal-entity.json`, which the
  owletly.com footer reads too; the values are the `issuer` setting's, an empty ABN is never printed), so Stripe prints it
  on every invoice it issues. The line last sent is kept on the subscription (`provider_invoice_footer`); when the `issuer`
  setting changes (the ABN recorded in ops, the registered name) the sweep step `legal_footer` and the next checkout
  (`ensureCustomer`) send the current line to every customer whose line differs (`payment.Provider.UpdateCustomer`,
  `POST /v1/customers/{id}`), once, and record it; invoices already finalised keep theirs
  [`TestLegalFooterFollowsTheIssuerSetting`, `TestLegalFooterMatchesTheSharedFile`].
* State is **mirrored from verified webhooks**: the event only routes; the subscription is pulled
  (`RetrieveSubscription`) and copied (status, plan, price, period, cancel flag). The plan is the price actually
  charged (its `owletly_plan` metadata or lookup key) when that names a plan, else the subscription's `owletly_plan`
  metadata: a plan switched in the customer portal changes the price, not the metadata (BUG-0474, 2026-12-13). A subscription of
  another customer, a Connect event (`account` set) or another owner's event is ignored. `invoice.paid` /
  `invoice.payment_failed` are mirrored as Owletly invoices; a failure starts the same grace / suspension clock as the
  bKash rail (Stripe sends its own reminders). A mirrored invoice's plan (its `plan_code`, its line and the `plan` of
  `billing.invoice.issued` / `.paid`) follows the same rule on the invoice itself: the prices its lines charge first
  (the subscription's own period line, then the other charging lines; a credit for unused time is on the old price and
  names nothing), then the `subscription_details.metadata` it carries, then the workspace's plan. The metadata an
  invoice carries is as stale as the subscription's after a portal switch, and the switch's proration invoice can
  arrive before `customer.subscription.updated`, so neither the metadata nor the workspace's plan alone would do
  (BUG-0474 review, 2026-12-13). The simulator's proration invoice for an in-place upgrade (a ladder plan moving to
  modules, an added module) carries the subscription as updated, like Stripe's, so it is mirrored under the new plan
  (BUG-0994: it carried the subscription from before the change, and a move from Growth to modules became a Growth
  invoice) [`TestLadderPlanToModulesProrationInvoiceIsModules`].
* **Renewals waiting for 3-D Secure (§6.2.1)**: `invoice.payment_action_required` is handled since 2026-12-03.
* **Modules** (0.3): bought by checkout and changed **in place** with `payment.SubscriptionUpdater` (§3.11.3); a second
  checkout of the same selection reuses the open session and a duplicate subscription is cancelled and refunded (§3.12).
* **Change plan** (ladder plans): a workspace with a Stripe subscription gets a
  new checkout for the new plan whose trial runs to the end of the paid period; when the new subscription is
  verified it becomes current and the old one is cancelled (immediately, no refund — the old period was paid in
  full). This is deliberate, like the bKash rail's next-cycle policy (§3.2 "Plan changes"): the payment port does update
  a subscription in place (`payment.SubscriptionUpdater.UpdateSubscription` with `proration_behavior`, since 0.3), but
  billing uses it only for modules and product tiers (§3.11.3, §3.14.11) and for a ladder plan's move to modules, which
  Stripe prorates at once. The ladder is legacy (§3.11.5); a prorated in-place change from one ladder plan to another
  would be a new product choice for the founders (D-1060's "upgrades like Claude's" is built for modules and tiers),
  not a gap in the port (BUG-1000). **Resume** clears `cancel_at_period_end` at Stripe in place since 2026-12-12
  (`payment.SubscriptionResumer`, BUG-0440) and mirrors the answer at once. Cancel and resume keys carry the subscription
  row's version (`…:<sub_id>:<version>:cancel|resume`), so a cancellation after a resume is a new request: Stripe replays a
  reused key's stored response for 24 h without applying it, so with the old fixed key such a cancellation never took
  effect. In simulator mode the customer portal is a TEST page (kind `portal`) that only leads back to the console.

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
| `billing.subscription.updated` | plan scheduled / changed, renewal, trial extended, cancel scheduled / resumed, grace, mirror | same (payload asserted since 2026-12-13, BUG-0478) |
| `billing.subscription.past_due` | an invoice is overdue / a card payment failed | same |
| `billing.subscription.suspended` | grace ended (flag on) | same (`reason: nonpayment`) |
| `billing.subscription.reactivated` | a payment / ops lifted a billing suspension | same |
| `billing.subscription.cancelled` | the paid plan ended (cancellation, Stripe deletion) | same |
| `billing.invoice.issued` / `.paid` / `.voided` | invoice lifecycle (`.voided`: `reason` = `superseded`, `superseded_by_card`, `expired`, `ops: <reason>`…; payload asserted since 2026-12-13, BUG-0478) | `InvoiceEvent`: `invoice_id, subscription_id, number, kind, plan, rail, status, currency, amount_minor, period_start, period_end, due_at, paid_at, reason`; `.issued` of a Bangladesh invoice adds `document_url`, `document_urls` (§3.15) |
| `billing.payment.failed` | a provider attempt failed / mismatched / a Stripe invoice failed | `invoice_id, subscription_id, rail, provider, failure_code, currency, amount_minor` |
| `billing.credit_note.issued` | a refund was recorded | `credit_note_id, invoice_id, number, invoice_number, rail, currency, amount_minor, tax_minor, off_platform` |
| `billing.tokens.granted` / `.expired` | a bucket of action tokens started / expired (§3.14) | `bucket_id, source, product, tier, pack, grant_kind, tokens, expires_at, reason` |
| `billing.tokens.low` / `.empty` | the balance became low / empty (once per level and newest bucket) | `mode, available, low_at, allowance` |

Since 0.2 `InvoiceEvent` also carries `net_minor, tax_minor, tax_status, tax_regime, tax_code, tax_rate_bps, vat_withheld_minor`.

Consumed (0.4): `identity.tenant.created` (the trial), `shield.assessment.completed` (meters `shield_full_check`) and
`live.session.started` (meters `live_session`); a metering consumer never fails (a billing fault queues the charge).

The catalog entry for these events is §3.15 of [event-catalog.md](../event-catalog.md).

## 8. Settings, flags and actions

Settings are **global only**: billing always reads `defaults ⊕ global` (a tenant override is ignored), except `tokens`
(§3.14.10), which the meter reads per workspace.
`plans`, `free_plan`, `trial_plan`, `trial_days_default` (14), `trial_end_action` (`downgrade_to_free`),
`trial_reminder_days` (3), `dunning_schedule_days` ([0, 3, 7]), `grace_days` (7), `payment_terms_days` (0),
`checkout_invoice_ttl_days` (7), `invoice_prefixes` ({bkash: OWL-BD, stripe: OWL-INT}), `issuer` ({legal_name "Lumetrix",
abn, address_lines[], email}: the one legal seller and invoice issuer, ADR-0028 — the reports' `holder_entity` and the seller's
`legal_name` / address / email / ABN on the invoice tax snapshot; operators enter the legal values in ops, none are in code),
`bd_collection_agent` ({legal_name, bin, address}: optional, empty by default; one legal line on Bangladesh invoices when set),
`issuer_bd` / `issuer_intl` ({name, address, tax_id, timezone}; `entity` deprecated and derived from `issuer.legal_name`),
`public_api_base_url` and `console_billing_url` (operator only;
empty since 2026-12-12, BUG-0464: owletly-core's public API origin `OWLETLY_PUBLIC_API_URL` (required in production since
2026-12-28), and the console's `/billing` (`OWLETLY_CONSOLE_URL`, else derived: `app.<domain>` of `OWLETLY_PUBLIC_BASE_URL`); localhost in
development; an operator's value wins, and one left on localhost on a production deployment degrades health:
`unreachable_urls`; a `console_billing_url` on another origin than `OWLETLY_CONSOLE_URL` does too, `stale_console_urls`),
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
2026-12-11 (0.4, §3.14): `pricing` (global only; the v2 catalogue, default `kb/product/pricing-v2.json`) and `tokens` {mode (off),
low_percent (20), low_floor_tokens (1500), notify (true), unmetered_actions ([]), daily_fail_open_cap (3000), alpha_monthly_tokens
(100000), grant_expiry_days (90)} — the one billing setting operators may override per workspace; flags `billing.tokens_metering`
and `billing.meter.<action>` (on).
2026-12-02: `credentials.nagad.{merchant_id, merchant_number, merchant_private_key, pg_public_key}` (writeOnly, masked) and
`.base_url` (operator only), `nagad.{max_payment_minor, refund_window_days, source_note, verified_by_adviser}`; flags
`billing.provider.bkash.enabled` / `billing.provider.nagad.enabled` (on). Health shows `bkash_configured`, `nagad_configured` and
`bd_pay_providers` and is degraded (outside simulator mode) only when **neither** Bangladeshi wallet is configured.

Actions (all audited by the platform; tenant-scoped ones take `tenant_id` from the action call):

| Action | Notes |
|---|---|
| `billing.set_plan {plan_code, reason?}` | comp / migration: the plan starts now without payment. 409 while unpaid or for a Stripe-managed subscription (change it in Stripe, then sync). |
| `billing.extend_trial {days}` | only an Owletly trial (not a Stripe one) |
| `billing.mark_invoice_paid {invoice_id, reference, account?}` | **dangerous**; manual reconciliation (`payment_ref = manual:<reference>`), applied like a payment; `account` = the settlement account the money was checked in (Bangladesh: bkash or nagad; default the invoice's) |
| `billing.void_invoice {invoice_id, reason}` | **dangerous**; voiding the unpaid renewal forgives it: dunning ends, a billing suspension is lifted |
| `billing.run_dunning {as_of?, tenant_id?}` | global; runs the sweep now and returns a report; `tenant_id` restricts it to one workspace (always pass it with a dev `as_of` on a shared stack: without it every workspace is renewed, dunned and suspended as of that time); `as_of` refused in production |
| `billing.sync_from_stripe` | pull + mirror the Stripe subscription. The latest checkout's remembered session is pulled first (BUG-0572: every webhook lost, return link never opened): a subscription it created that is not the stored one goes through the same adoption rules as its webhook — a first card checkout, a Bangladesh card contingency checkout, a new card plan after a cancelled one, a plan change through a new checkout (the replaced subscription is cancelled) — outcome `active` (or `duplicate`); an unpaid, expired or no-longer-adoptable checkout, or one whose subscription is already the stored one, leaves the stored subscription mirrored (`mirrored`, `unchanged`); with nothing stored: `pending` (not paid yet), `failed`, `ignored`, else `nothing_to_sync`. The subscription summary (`contracts.SubscriptionSummary`, `GET /ops/v1/tenants/{tid}/billing`) carries `checkout_pending` while such a checkout is remembered and no card subscription was adopted from it, so the ops tenant panel offers **Sync from Stripe** for a Bangladeshi workspace still on its wallet rail, not only on the card rail (BUG-0991, 2026-12-19) |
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
| `billing.grant_tokens {tokens, kind, reason, expires_at?}` · `billing.approve_token_grant {request_id, decision, note?}` · `billing.list_token_grants {status?, limit?}` (global) | (0.4) free action tokens; above 50,000 a second operator approves (§3.14.8) |
| `billing.adjust_tokens {bucket_id, tokens, reason}` | **dangerous**; removes tokens from a zero-value bucket (negative only), never below zero |
| `billing.set_tiers {tiers, reason}` · `billing.migrate_to_tiers {tenant_id?, dry_run?}` (global) · `billing.token_statement {from?, to?, limit?}` | v2 tiers by an operator; the mapping of v1 subscriptions; a workspace's ledger |

## 9. Operations (runbook)

* **Health**: database, `contracts.Workspace`, valid settings, provider configuration (degraded in live integration
  mode without Stripe / bKash credentials), subscription counts per status, **MRR per currency** (active + dunning
  subscriptions; yearly prices / 12), last sweep report, `tax_setup_warnings` (missing BIN / ABN, rules awaiting a decision
  or an adviser; informational, never degrades).
* Tax, refunds, VDS certificates, the FX table and the revenue report: [runbook](../../runbooks/payments.md) §10.1–10.3.
* **A merchant paid but billing did not notice** (lost webhook): `billing.sync_from_stripe` (card; the latest card
  checkout not adopted yet — a first, contingency, re-subscription or plan-change checkout — is pulled by its session,
  BUG-0572) or open the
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
* **Action tokens** (§3.14; [runbook](../../runbooks/payments.md) §10.7): turn metering on per workspace or globally with
  `tokens.mode` (`shadow` first: nothing is refused), stop it at once with flag `billing.tokens_metering` off (or one action with
  `billing.meter.<action>` / `tokens.unmetered_actions`); a merchant out of tokens is helped with `billing.grant_tokens` (kind
  `compensation` or `goodwill`, a reason; above 50,000 a second operator approves).

## 10. Security and privacy

* No card data: card entry is Stripe-hosted only (SAQ A); requests carry ids, amounts and metadata.
* Webhooks are verified before parsing; forged, tampered, unsigned and expired bodies are 401 and change nothing;
  replays are acknowledged as duplicates. Unsigned bKash hints and client redirects are never trusted: the attempt is
  pulled, its reference and tenant checked, amount and currency matched (D-057).
* Public links are HMAC-signed with a key derived from `OWLETLY_LINK_SECRET` (label `owletly/billing/link/v1`), carry the
  tenant (needed under forced RLS) and expire (pay links 120 days after the due date, return links 7 days). They are
  verified with `OWLETLY_LINK_SECRET`, then each `OWLETLY_LINK_SECRET_PREVIOUS`, so a rotation keeps the links issued
  before it working while the old secret is listed (2026-12-12, BUG-0479; runbooks/payments.md §6;
  `TestLinkTokensSurviveRotation`, `TestBillingLinksSurviveALinkSecretRotation`).
* **Suspended workspaces can still pay.** The platform guard returns 403 `tenant_suspended` on every `/v1` route
  (billing included) and identity refuses sessions for suspended workspaces, so the public pay link deliberately
  skips the tenant-status check (kill switches still apply). Every dunning notice and the banner carry it.
  **The owner learns it at sign-in too** (BUG-0438, 2026-12-12): login, the two-step step and switch-tenant answer the
  workspace's **owner** with 403 `tenant_suspended` plus `workspace`, `pay_url`, `pay_via`, `invoice_number` and `amount` —
  still no token — from `port.SuspendedPayment` (`contracts.SuspendedPayLink`): while billing holds the suspension, the
  link of the suspension notice, i.e. the pay link of the oldest open renewal invoice (`pay_link`; once that link would
  end within a week — pay links end 120 days after the due date — a fresh link to the same invoice valid for 7 days, so
  an owner back after a long suspension never gets a dead link); on the card rail the
  provider's page of a payment waiting for 3-D Secure (`confirm_card`), else a fresh customer-portal session
  (`card_portal`, the same as `POST /invoices/{id}/pay` of a card invoice). An operator suspension (not billing's) has no
  link (paying would not lift it: "contact Owletly support"); other members keep `no_workspace` / `not_a_member`. The
  console sign-in shows the reason and the button (`apps/console/src/pages/LoginPage.tsx`). An owner who also has an
  active workspace signs in to that one instead; the session and `GET /me` then list the suspended workspace in
  `suspended_workspaces`, and the console shows it in the workspace switcher (group "Suspended") and in a shell notice
  ("Your workspace … is suspended", dismissible for the browser session): choosing it calls switch-tenant, and its 403
  opens a dialog with the same link (`apps/console/src/shell/SuspendedWorkspace.tsx`). An owner **already signed in**
  when the sweep suspended the workspace (sessions last 12 hours) keeps a session that reaches nothing — billing, `/me`
  and switch-tenant all answer 403 `tenant_suspended` — so the console's billing banner keeps the pay link it had read
  ("Pay now") and, when it has none (a reload, a new tab), offers **Sign in again to pay**, on the billing pages too:
  it ends the session and opens the sign-in, which says why and whose refusal then carries the link; admins and
  accountants are told to ask the owner, and the workspace switcher offers **Sign in again** to everyone, also when a
  switch from that session is refused by the guard (its `tenant_suspended` names no workspace, identity's always does)
  (`BillingBanner.tsx`, `useSignInAgain`; `BillingBanner.test.tsx`, `SuspendedWorkspace.test.tsx`).
* **Roles.** The platform RBAC map gives `billing.read` to owner / admin / accountant and `billing.manage` to the owner
  only (`rbac.ReadExempt` keeps `billing.read` out of the viewer rule, `Grants[accountant]` adds it, `Denies[admin]`
  removes `billing.manage`; BUG-0439, 2026-12-13), so `GET /v1/identity/roles` and `/me` list only what each role can
  use. Billing keeps its role gate in the router as defence in depth (`rbac_roles_test.go` keeps the two in step).
* Events carry no PII; notifications store owner user ids, not emails; credentials are never logged
  (`payment.Credentials` masks itself) and ops shows them masked.
* Tax profiles hold the buyer's legal name, address and tax id (business data; for a consumer, personal data): tenant table under
  forced RLS, edited by the owner only, copied onto the invoices they appear on (tax evidence), never put in events. The revenue and
  tax reports are cross-tenant aggregates for platform administrators only (`ops.billing.read`); `Revenue` / `TaxSummary` do no
  authorisation themselves — callers must (contract comment).

## 11. Testing

**Action tokens (0.4, §3.14)**: `tokens_test.go` (unit: the embedded catalogue equals `kb/product/pricing-v2.json`; the defaults
are a valid proposal with the founder's owlKEEPER prices; every validation rule; per-country action costs; tier quotes with the
Business bundle, yearly, extra seats, owlLIVE needing owlKEEPER, the pilot and the errors; the v1 → v2 tier mapping for trial,
alpha, paying, vouchers, cancelled and pilot workspaces; value recognition adding up without overflow; the spending order; the
prorated top-up and the low threshold; opaque action ids) and `tokens_integration_test.go` (DB: shadow and enforce, idempotent
replays, the refusal that writes nothing, the started action's bounded debt repaid by the next grant; the modes, kill list, flags
and coming-soon actions; spending order, plan expiry without rollover, pack value per token, breakage and the token revenue with
its liability; parallel charges never spending a token twice; reservations, settle, release, the sweeper, a late settle and a
settle beyond the balance; FORCED RLS on all five tables, isolation and the append-only ledger even for a platform transaction;
the API's roles, a pack bought by Nagad through the simulator with its tax-inclusive invoice, bucket, notices, usage, statement
and refund; grants waiting for a second operator, self-approval refused, adjustments; plan periods, the upgrade top-up and the
alpha grant; grants owed by tiers mapped while metering was off (Free start, the running plan period) given once metering starts;
shield checks metered from the event and included with full_shield; owlLIVE sessions metered from the event (the month's first free,
a redelivery charges nothing, a running session's shortfall is a debt, included with live_unlimited); fail open with the queued
retry and the daily cap; low and empty notices once; tier quotes and the catalogues). `tokens_conversation_integration_test.go`
(2026-12-12): a template-only conversation is charged 3, never 15; an upgrade totals 15 (12 charged, the row marked); replays and
late auto-replies charge nothing; 8 parallel upgrades and an auto-reply racing an AI chat each total 15; at a low balance the
upgrade needs only 12 and an auto-reply is held when an AI chat cannot be; usage and the statement per conversation. `closer/tokens_integration_test.go`: a
template conversation is an auto-reply charged once per conversation, again after 24 hours, fails open, hands over at zero and never
meters the sandbox; with the AI model a template reply is an auto-reply, a model reply upgrades it (`ai_chat_upgrade`) and then
nothing more is charged, a model's conversation is an AI chat, and at a low balance templates answer without the model; a WhatsApp
template broadcast reserves one promotion per recipient, settles the templates delivered, is not metered without a template and
does not start at zero; a person's template outside the window holds and settles one `whatsapp_utility`, a reply inside the
window is free and at zero the template is not sent (422). `shield/tokens_integration_test.go`: a confirmation call is held before
it is placed and settled when answered, freed when unanswered; at zero no call is placed and the order waits in manual review;
a billing failure lets the call go ahead; the action id never carries the phone (`shield/usage_test.go`: extra minutes).
`e2e/tokens_test.go` (the running stack): the public catalogue's v2 products, actions and packs; a workspace in shadow mode, an
ops grant, a pack bought with bKash on the TEST page and its tokens arriving. Every test checks that each bucket's
`tokens_left` equals the sum of its ledger rows.

`services/core/internal/modules/billing/*_test.go` (unit + DB integration through testkit; `contracts.Workspace` is a
fake that embeds the interface, the payment simulators deliver webhooks into the router in-process):
rail selection per pack and collection per capability; gapless numbering per rail (including a rolled-back issue
and a superseded invoice); the dunning state machine with a fixed clock (day 0 / 1 / 3 / 7 / 14, late sweep, ops
extension) and end to end (past_due → grace → suspended → reactivated by paying the public link while the API is
closed); flag off; operator suspension kept; trial reminder / end; scheduled change at renewal; cancel / resume;
bKash approve / decline / retry and the lost-webhook hint; Stripe through the simulator (trial, renewals, failure →
suspension → recovery, plan change replacing the subscription, the portal's TEST page, cancel → resume in place → cancel
again, cancellation); the **real Stripe adapter
against an httptest fake** (request shapes, idempotency keys, signed fixture events, forged / tampered / unsigned /
expired refused, replay dedupe, foreign customer and Connect events ignored, invoice mirroring, deletion); tenant
isolation and forced RLS; owner-only manage; ops actions (confirmation, audit, `as_of`); entitlement enforcement
never disabling platform modules; settings schema and rules; the periodic job path; the demo seed (idempotent, no
dunning; since N-08 on 2026-12-12 the dev demo workspace holds v2 product tiers only — plan `modules` with the items
`tier_keeper_pro`, `tier_erp`, `tier_connect`, `tier_live`, `tier_xr` priced from the v2 catalogue, three paid monthly
invoices of one line per tier, token tiers derived from those items at once — never the ladder plan Growth next to v2
tiers; the ladder plan only while the v2 catalogue is not approved; an existing database keeps the subscription it has,
`TestSeedPutsDhakaThreadsOnTiersIdempotently`); health counts and MRR.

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
unchanged, switch off → 503 `card_contingency_off` with the subscription running, cancel → return to the Bangladesh rail and a BDT
purchase again); an overdue BDT invoice superseded (wallets killed, voided `superseded_by_card`, dunning ended, each rail's revenue); a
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
   card still go through a replacement checkout (§6.2: the new one trials to the period end, so nothing is charged twice).
   Clearing `cancel_at_period_end` goes through the port since 2026-12-12 (BUG-0440).
2. **Suspended workspaces cannot reach the console** (identity refuses the session, the guard refuses `/v1`): they
   pay through the public pay link in their notices, and since 2026-12-12 the owner's refused sign-in carries the same
   link, as does the switch to it of an owner signed in to another workspace (the switcher and a shell notice list it;
   BUG-0438, §10); a session open when the suspension came gets "Sign in again to pay" in the billing banner. Still
   not built: an owner-only, billing-only session (invoice history, tax profile) for a
   suspended workspace; notices are console-only (no e-mail yet), so an owner who never signs in learns of the
   suspension only from the notices they read before it.
3. **RBAC** cannot express "read for owner, admin and accountant" or "owner only"; billing gates roles itself.
4. bKash automatic renewal is not built: a pay link per cycle (`pay_link_per_cycle`). A bKash agreement (tokenized checkout
   with agreement) would not change that, since each payment still needs the payer's PIN on bKash's page; automatic
   renewal needs bKash's Subscription Payment or Direct Charge product, enabled by bKash (§3.8, ADR-0021 counsel item 3,
   BUG-0500).
5. Tax is computed (§3.5) but **not adviser-verified**: the BD rate decision (VAT15 vs VAT5 vs VATEX), who the Bangladeshi authority
   treats as the supplier on the Bangladesh rail (Lumetrix or a collection agent, CF-01) and its BIN, Lumetrix's GST registration and
   the export evidence rules are open questions (kb/legal/tax-per-market.md §9).
   Not built yet: electronic Mushak-6.3 / NBR-approved software (the PDF itself exists since 2026-12-23, §3.15),
   the customer country's own VAT / GST (reverse-charge wording per country needs an adviser), Stripe refunds mirrored
   automatically (refunds are recorded by ops), migrating existing Stripe subscriptions to a new tax rate (no
   `UpdateSubscription` in the port), a VDS-aware refund, credit notes executed on the provider, and VAT on a refund of an
   invoice paid partly by certificate.
7. The revenue report reads the whole period in one query (bounded to 400 days); a materialised monthly table is the next
   step at scale. The reporting total is a management view; with one holder (ADR-0028) counsel item Q13 narrows to how Lumetrix
   reports its Bangladesh-rail revenue (the per-rail tax split stands).
6. The event catalog section for billing is §3.15 of [event-catalog.md](../event-catalog.md) (done).
8. **Bangladesh card contingency (§3.10)** — the screens are built: console Plan & billing → "Pay by card" and card prices on
   Choose a plan (`apps/console/src/modules/billing/components/CardContingency.tsx`, `pages/Plans.tsx`), console Payments →
   Providers → SSLCommerz (shoppers' cards, `payments/components/SSLCommerzCard.tsx`), ops Payments → Bangladesh contingency
   (`apps/ops/src/pages/contingency/`). Still open:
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

10. **Action tokens (§3.14) not built yet** (the console's screens are built: Action tokens with pack purchase and pack refund,
   `apps/console/src/modules/billing/pages/Tokens.tsx`, and the tier purchase on Plans, `pages/Products.tsx`): the site's v2 pricing page refreshed to the approved USD / AUD prices (its
   committed snapshot, `npm run pricing:snapshot -w @owletly/site`); retiring the v1 module selection from the console (the API
   still sells modules to keep existing module subscribers working); tier sales by card for Bangladeshi workspaces under the card
   contingency (bKash and Nagad sell them); a Bangladeshi public-holiday calendar for the pack refund window
   (`pricing.refunds.public_holidays`, empty until an operator fills it: only the Friday-Saturday weekend is skipped); a fewer
   extra seats change applies at once (seat limits are only warned about);
   owlLIVE's own `Reserve` before a session starts (so a NEW session is refused at zero; today billing meters sessions from
   `live.session.started`, never refusing one) and owlLIVE's AI comment replies as `ai_chat`; the callers of shopper `sms` (when a
   BTRC aggregator exists) and `ai_draft` (connect's listing writer, when an AI model writes drafts); a **basic-only Shield**
   (shield skipping its verification routing and advance-fee gate for Free start tiers and at a zero balance: today the full
   check runs for every workspace, charged only on Pay as you go and never at zero, a founders' question, review 2026-12-11);
   matching an inbound question to the merchant's quick replies at zero (today a fixed holding reply; an automatic quick reply
   could answer the wrong question); the console's pack buttons showing "not on sale yet" while `pricing_not_approved` or
   `tokens_not_metered` would refuse them, and ops showing `revenue_reversed_minor` (apps); module entitlement checks in the port
   (403 `module_not_entitled`: today the platform's module enablement decides); token figures in closed revenue months; auto
   top-up (no saved payment method); the fail-open daily cap is counted per process. Counsel items CF-T1 to CF-T4 must close
   before `enforce` with real money.

## 13. Change history

* 2026-12-25 — **the autopilot's terms** (D-1681, public beta C10, §3.14): the catalogue's `autopilot` block, the feature
  `autopilot_act` on the ERP and ERP Pro plans (ERP Pro's `approvals` line removed: the inbox is on every plan), a
  `never_metered` line for the autopilot's own work, validation of the rule; no price changed. Review: the act tiers are
  fixed (`AutopilotActTiers()`), the act feature is fixed (`AutopilotActFeature`), the block is required and the tiers
  listing `autopilot_act` are checked even without it (an override deleting the block used to skip every check).

* 2026-12-23 — **the Mushak-6.3 PDF** (E13, §3.15): job `billing.document` renders every Bangladesh invoice to the NBR form
  in Bangla and English (`platform/pdf`, pure Go, embedded Noto fonts under the SIL OFL) into `billing.invoice_documents`
  (0077), served under a signed public link and to signed-in readers, both links in the invoice e-mail through the
  issued event; console download buttons; books prints a merchant's documents with the same renderer behind the
  Bangladesh pack.
* 2026-12-12 — **a suspended workspace's owner is told where to pay at sign-in** (BUG-0438, §10): port extension
  `contracts.SuspendedPayLink` (`SuspendedPayment`: pay link, 3-D Secure page or customer portal), used by identity's
  session answer (403 `tenant_suspended` with `pay_url`, no token); an owner signed in to another workspace finds the
  suspended one in `suspended_workspaces` (session and `GET /me`), the console's switcher and a shell notice, and its
  switch answers with the link; a console session open when the suspension came offers "Sign in again to pay" (billing
  banner) and "Sign in again" (switcher), which end it for that sign-in. **Ops lists a tenant's invoices from billing**
  (BUG-0453): port extension `contracts.BillingInvoices` (`RecentInvoices`, newest first, at most 50, `more`), served as
  `invoices` / `invoices_more` by `GET /ops/v1/tenants/{tid}/billing` (latest 25; the ops app no longer folds ~7 days of
  invoice events when billing answers). No migration. Tests: `suspended_pay_integration_test.go`,
  `identity/suspended_owner_integration_test.go` (login by default and by slug, switch-tenant by slug and id, other
  members, billing failing, `suspended_workspaces` in the session and `GET /me`), console
  `shell/SuspendedWorkspace.test.tsx`, `ops/payments_billing_integration_test.go` (`TestOpsTenantBillingListsInvoices`), e2e
  `TestBillingBkash` (the refused sign-in carries the pay link).

* 2026-12-12 — **0.4.2: the founders' pricing fixes** (pricing.md §8.1, ADR-0027): catalogue v2.2 (`approved_on` 2026-12-12) —
  a new action **`auto_reply`** (rules and templates, no AI model: 3 tokens per customer conversation) beside `ai_chat` (15), the
  pair `ai_chat.supersedes = auto_reply` (a conversation is charged at the highest type used, never both; an upgrade charges only
  the difference), **SMS 8 tokens** in Bangladesh (branded 8), the AI chat quoted per customer conversation, never per reply.
  Port: `hold_id` on `Reserve`, `hold_action` / `hold_id` on `Settle`, `billed` in results; usage counts a conversation once
  under what it is billed as; statement rows carry `billed` and `upgrade`; the public catalogue's actions carry `supersedes`.
  closer charges each conversation as the type its replies were (§3.14.4). No migration. Tests:
  `tokens_conversation_integration_test.go`, `tokens_test.go`, `closer/tokens_integration_test.go`.

* 2026-12-11 — **0.4.1: the founders approved the v2 prices** (Q-T1 to Q-T7, D-1130 to D-1136; ADR-0027 Accepted): the catalogue
  is `approved` (v2.1: BDT unchanged; USD and AUD moved closer to foreign tools, token US$6 / A$9 per 1,000, WhatsApp and SMS
  per-country token costs re-derived); **plan tokens roll over once** up to one month's allowance of the plan held, spent first,
  valued from the paid period (§3.14.3, `tokens_rollover.go`); packs valid 365 days; **an untouched pack is refundable on request
  within 3 business days** (Bangladesh Sunday to Thursday; `POST /v1/billing/tokens/buckets/{id}/refund`, ops
  `billing.refund_pack`, refund reason `pack_unused`, credit note on completion; §3.14.5); extra seats Tk 190 / US$4 / A$6 from the
  highest tier; **product tiers on sale** through the modular envelope (items `tier_<tier>` with quantities, purchase, upgrade
  now, downgrade at the period end, card rail; §3.14.11), the alpha and the pilot before charging still charge nothing; a dropped
  product falls back to its Free start tier. Migration 0073 (refund reason, item quantity, stored `pricing` overrides
  superseded). Tests: `pricing_approved_test.go`, `pricing_approved_integration_test.go`.
* 2026-12-11 — **0.4.0: action tokens** (ADR-0027, Proposed; founders' D-1121 to D-1126; §3.14): the v2 catalogue (setting
  `pricing` = `kb/product/pricing-v2.json`, validated apart from v1), product tiers derived from the v1 subscription (the migration of
  existing subscriptions), the optional port `contracts.Tokens` (charge, reserve, settle, release, balance; idempotent; per-workspace
  lock; modes off / shadow / enforce; bounded overdraft; fail open with a daily cap), the append-only ledger and buckets (migration
  0072: `workspace_tiers`, `token_buckets`, `token_ledger`, `token_reservations`, `token_grant_requests`, invoice kind `tokens`),
  Free start, plan, upgrade and alpha grants, packs paid by bKash, Nagad or card with tax-inclusive invoices, pack refunds, expiry with
  breakage, low / empty / expiring notices, token revenue (deferred, usage, breakage, liability; `RevenueReport.tokens`), ops grants
  with a second approver above 50,000 and adjustments, tier quotes and the catalogue's products, tiers, packs and actions, jobs, events,
  flags, the metric `billing_tokens_metered_total`; closer meters the AI chat (hands over at zero) and WhatsApp template broadcasts
  (reserve / settle; never half-sent) and every other WhatsApp template (`whatsapp_utility`: paused at zero, 422 for a person's
  send); shield holds and settles confirmation calls (answered = one call plus extra minutes; unanswered free; at zero the order goes
  to the manual call queue); billing meters full Shield checks from shield's event and owlLIVE sessions from live's (one free a
  month; `live_unlimited` included). Tests: `tokens_test.go`, `tokens_integration_test.go`, `closer/tokens_integration_test.go`,
  `shield/tokens_integration_test.go`, `shield/usage_test.go`.

* 2026-12-11 — review gaps (money batch): **usage counters with warn-first limits** (§3.11.8; P2-14): `contracts.UsageCounter`
  implemented by identity (seats), sales (orders), shield (checks) and closer (AI conversations), `GET /v1/billing/usage`, job
  `billing.usage_check`, setting `usage`, notices `usage_near` / `usage_over`; nothing enforced. **Modules on the Bangladesh card
  contingency** (§3.10): `POST /subscription/modules {…, provider: "stripe"}` (`cardModules`) and the card quote; module changes on
  the card rail while the contingency is offered (503 `card_contingency_off` otherwise), taxed as its export; items adopted from
  BDT are re-priced in the card currency; 422 `modules_not_on_card_contingency` is gone. Tests: `card_modules_integration_test.go`,
  `usage_integration_test.go`, `modules/all/usage_integration_test.go`.

* 2026-12-24 — public beta, track B1 (the entitlement fix of the beta plan): branches and warehouses exist for every
  workspace (`stock.branches`), so the copy says so — the legacy v1 module is **"owlERP POS"** (the point of sale alone,
  coming soon until B3-B5, counter payments recorded against the merchant's own accounts, D-1679), the ERP product sells
  "branches and warehouses; POS when it ships", and the ERP tiers' `locations` limit (1 / 1 / 1 / 3: the "up to 3 branches
  or warehouses" of ERP Pro) is a fifth warn-first usage limit counted by stock through `contracts.Branches` (§3.11.8);
  nothing is gated by plan (D-1059). The committed site snapshot (`apps/site/src/pricing/catalog.snapshot.json`) and the
  demo recordings carry the same text. Tests: `branches_copy_test.go` (`TestCatalogCopyMatchesWhatShipped`),
  `usage_integration_test.go`, `modules/all/usage_integration_test.go`, stock's `TestBranchesCountLocations`.
* 2026-12-25 — public beta, track B3 (owlERP POS shipped, [pos.md](pos.md), [ADR-0029](../../adr/0029-branches-branch-scoped-roles-and-pos.md)):
  the legacy v1 module `pos` is **available** and switches the `pos` module (it listed `stock` while POS did not exist);
  its copy sells counter sales per branch, cash sessions and returns with counter payments recorded against the
  merchant's own accounts — no "Phase 3", and no offline sales until the POS app (B4); the ERP product's summary reads
  "…branches and warehouses, and counter sales with owlERP POS" (pricing v2 JSON, the KB copy and the site snapshot).
  The review renamed the v2 add-on "owlERP POS outlets" (no "Phase 3", no `offline_sales` feature; extra outlets go
  on sale once outlets are counted, B9) and relabelled ERP Pro's `pos_one_outlet_when_available` "One POS outlet
  included", as the §3 module table shows. The demo recordings (`apps/demo/fixtures`) carried the earlier copy until the phase 3b follow-ups refreshed their catalogue answers (BUG-1317, BUG-1375; `apps/demo/src/recorded-copy.test.ts`).
  Tests: `branches_copy_test.go` (`TestCatalogCopyMatchesWhatShipped`), `catalog_test.go`.
* 2026-12-25 — public beta, track B4 (the POS app sells offline, [pos.md](pos.md) §12): the copy now says so — the v1
  module's description "counter sales per branch that keep selling offline, cash sessions and returns…" and the v2 outlet
  add-on's summary "counter sales that keep selling offline, cash sessions and returns" (pricing v2 JSON, the KB copy and
  the site snapshot); the add-on still lists no `offline_sales` feature (every outlet sells offline, nothing is sold apart).
  Tests: `branches_copy_test.go` (`TestCatalogCopyMatchesWhatShipped`), `apps/site/src/pricing/page.test.ts`.
* 2026-12-25 — public beta, track B9 (**POS outlets counted**, §3.11.8): a sixth warn-first usage limit `pos_outlets`
  (`contracts.LimitPOSOutlets`), counted by pos through `contracts.POSDays` (branches with a register not archived), shown in
  `GET /v1/billing/usage` as "POS outlets" (period now) and warned about by `billing.usage_check` like the others; nothing is
  refused. The tier entitlements turn ERP Pro's published `pos_outlets_included` (1) and the outlet add-on's per-outlet
  `pos_outlets` × quantity into one `pos_outlets` limit (a sum: extra outlets add to the one included; previously the add-on's
  quantity was ignored and the included count was a key nothing counted). The add-on stays `coming_soon`; its summary now
  says "Extra outlets are coming soon." instead of tying the sale to counting. Tests: `TestTierEntitlementsCountPOSOutlets`, `TestTierItemsPriceEntitleAndSeat`, `TestUsageCountersWarnFirst`,
  `modules/all/usage_integration_test.go`, pos `TestPOSOutletsCounted`.
* 2026-12-25 — review of track B9: POS outlets are never `near` (a workspace using ERP Pro's included outlet was warned for
  using its plan): `ok` at 100 %, `over` past it, warned once (`TestUsagePOSOutletsAtTheLimitAreNoWarning`); the tier quote's
  `limits` merge like the entitlements (`tierLimits`): `pos_outlets` = included + quoted outlets, no `pos_outlets_included`
  key of its own (`TestTierQuoteLimitsMatchEntitlements`); the console's plan limits show "POS outlets" when a plan sets
  them (`limitRows`, `LimitKey` `pos_outlets`).
* 2026-12-01 — 0.1.0: first version (ADR-0021 Flow A): plans, subscriptions, invoices, dunning, suspension through
  `tenant_suspended`, entitlements, bKash and Stripe rails, ops actions, demo seed.
* 2026-12-02 — 0.2.0 (founders' request: tax per market, revenue by holder account, bKash terms): country-locked VAT / GST on
  invoices via the platform tax engine, issuer country / registration / fiscal-year numbering, tax profiles, VAT withheld at
  source, credit notes, Stripe tax rates and mirrored invoice tax, the FX table, `Revenue` / `TaxSummary` on the port (ops reports),
  bKash collection rules and notice; migration 0003 (legacy invoices untouched).
* 2026-12-22 — one holder (D-1675, [ADR-0028](../../adr/0028-lumetrix-sole-owner.md)): Lumetrix is Owletly's sole owner, seller of
  record and invoice issuer on every rail; `patihash` leaves the model (`contracts.HolderPatiHash` removed, `contracts.Holders` =
  `[lumetrix]`; `?holder=patihash` → 400). Report periods, month rows and token figures follow each **rail's** filing zone; the
  holder level is one row per currency; MRR under an account filter covers the account's rail. New settings `issuer`
  {legal_name, abn, address_lines, email} (rendered on the tax snapshot's seller line with the public name kept) and
  `bd_collection_agent` {legal_name, bin, address} (one legal line on Bangladesh invoices only, off by default); `issuer_*.entity`
  deprecated. Migration 0076 relabels stored holder values (token buckets, invoice snapshots' entity, closed-month snapshots,
  settings layers), writes its counts to one audit row, drops its helper function and locks `token_buckets.holder` to `lumetrix`.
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
* 2026-12-12 — BUG-0464: `public_api_base_url` and `console_billing_url` default to "" and resolve from the deployment
  (config `APIBaseURL`: `OWLETLY_PUBLIC_API_URL`, else `OWLETLY_PUBLIC_BASE_URL`; config `ConsoleBaseURL`: `app.<domain>`
  of `OWLETLY_PUBLIC_BASE_URL`; localhost in development; since 2026-12-28 `OWLETLY_PUBLIC_API_URL` is required in
  production and the console is `OWLETLY_CONSOLE_URL`) instead of localhost dev ports, which a production deployment's
  pay links, provider return URLs and bKash callbacks used (`TestPublicURLsFromTheDeployment`); an operator's localhost
  value on a production deployment degrades health (`unreachable_urls`, config `UnreachableURL`). BUG-0475: migration
  `0074_tenant_fk` gives the 14 tenant tables their foreign key to `platform.tenants` (`TestTenantTablesReferenceTenants`).
