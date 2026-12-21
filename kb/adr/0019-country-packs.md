---
status: "accepted"
date: 2026-11-17
decision-makers: ["Founders", "Platform architect"]
consulted: ["Books lead", "Shield lead", "AI lead", "Stock lead"]
informed: ["All engineers"]
supersedes: ["PRD v1 §4 Out-of-scope 'markets outside Bangladesh during Phases 1–4' (as an architectural constraint)"]
tags: [i18n, localisation, tax, expansion]
---

# ADR-0019: Country packs (tax, couriers, wallets, language, address model, calendars) — Bangladesh first, not Bangladesh only

## Context and Problem Statement

Owletly launches in Bangladesh, but the founders' goal is a next-generation ERP/CRM that competes with Odoo
across emerging markets where conversation-driven, cash-on-delivery commerce dominates. PRD v1 hard-wires
Bangladesh into the design: Bengali-only voice/NLP, bKash/Nagad, Steadfast/Pathao, implicit BDT
amounts, and month-based seasonal pricing — while festival seasons it names (Eid, Ramadan) follow the
lunar Hijri calendar and move ~11 days earlier every year, so month ranges cannot express them
(related to BUG-0009). If country specifics leak into module code as `if country == "BD"`, the second
market will cost a rewrite. How do we localise deeply for Bangladesh while keeping expansion cheap?

## Decision Drivers

* Bangladesh must feel native: Bengali script and Banglish, ৳ and lakh/crore grouping, Division →
  District → Upazila/Thana addresses, VAT invoices, local couriers and wallets, local festivals.
* Adding a country should be mostly data + adapters, not changes across 13 modules.
* Tenants in different countries can coexist in one deployment.
* Tax rules change; they must be versioned and dated.

## Considered Options

* **Country packs**: per-country, versioned bundles of data + small adapters resolved by the tenant's `country`, consumed through platform interfaces
* Hard-code Bangladesh now, generalise later
* Per-country forks/deployments of the codebase
* Fully generic configuration by each merchant (no packs)

## Decision Outcome

Chosen option: **country packs**, because they let us go deep on Bangladesh immediately while keeping
every country-specific rule behind an interface with a second implementation path.

A country pack (ISO 3166-1 alpha-2 code, e.g. `BD`) provides:

| Area | Bangladesh pack (`BD`) content | Consumers |
|---|---|---|
| Currency & formatting | `BDT` (exponent 2), symbol `৳`, lakh/crore digit grouping, optional Bengali numerals (০–৯) | platform/money, `@owletly/ui` |
| Time & calendars | `Asia/Dhaka` (UTC+06:00, no DST); Gregorian + Bengali calendar dates (e.g. Pohela Boishakh); **event calendar with dated, per-year ranges** for Eid-ul-Fitr, Eid-ul-Adha, Ramadan, Durga Puja, Pohela Boishakh, monsoon season — published per year by the pack, overridable per tenant | stock pricing (seasonal/event rules), pulse, play |
| Phone | E.164 `+880`, mobile pattern `+8801[3-9]XXXXXXXX`, parsing of local forms (`01…`, `8801…`, Bengali digits) | `contracts.NormalizePhone`, shield, crm |
| Address model | Division (8) → District (64) → Upazila/Thana → Union/Ward/Area + free text; gazetteer with Bengali and English names and common misspellings; inside/outside-Dhaka delivery zones | crm, checkout, shield (address quality `q`), courier booking |
| Tax | VAT rules (rates, inclusive/exclusive pricing, invoice requirements such as the Mushak tax-invoice format), effective-dated rule versions | books |
| Couriers | provider list + adapters: Steadfast, Pathao, RedX (contract §8) + zone/charge tables | shield, sales |
| Wallets | bKash (tokenized checkout), Nagad (contract §8); others later | shield (advance fee), checkout, books |
| Language | locales `bn-BD`, `en`; Banglish transliteration lexicon; voice locale for STT/TTS | owletly-brain, closer, shield voice, `@owletly/ui` i18n |
| Shield priors | default `prior_refusal_rate`, high-value threshold, delivery charge defaults | shield settings defaults |
| Chart of accounts template | BD-oriented COA (VAT payable, courier receivables, mobile-wallet clearing accounts) | books |

Mechanics:

* `platform.tenants.country` (ISO 3166-1 alpha-2, default `BD`) selects the pack; packs are embedded, versioned data
  (JSON/YAML) plus Go/Python adapters behind interfaces. Proposed location:
  `services/core/internal/platform/countrypack/<cc>/` and `services/brain/…/locales/<locale>/`
  (platform and AI teams confirm in their module docs).
* Module code asks the pack (`pack.Phone().Normalize`, `pack.Tax().RulesAt(date)`,
  `pack.Calendar().Events(year)`), never branches on country codes.
* Tenant settings may override pack defaults (e.g. their own delivery charges, extra event dates).
* Out-of-scope statement in PRD v1 remains true as a **go-to-market** decision (Phases 1–4 sell only in
  Bangladesh) but is not an architectural constraint.

### Consequences

* Good, because Bangladesh specifics are complete and explicit (and testable as data).
* Good, because a second country is a new pack + adapters, not a rewrite.
* Good, because lunar festivals are modelled correctly as dated ranges, not months.
* Bad, because an extra abstraction layer and the discipline to keep country logic out of modules.
* Bad, because pack data (tax rules, gazetteer, festival dates) needs an owner and a yearly update
  routine (festival dates published ahead of each year; tax rules on each budget).

### Confirmation

* Grep lint/review: no `"BD"`, `"BDT"`, `+880` or `Asia/Dhaka` literals outside country-pack code,
  config defaults and tests.
* Pack tests: phone normalisation table; gazetteer lookups (Bengali/English/misspelt); calendar returns
  dated ranges for the current and next year; VAT rule selection by date.
* Stock pricing tests include an event range crossing a month boundary and a seasonal range wrapping the
  year end (Nov–Feb) — the BUG-0009 regression.

## Pros and Cons of the Options

### Country packs

* Good, because deep localisation with a clean expansion path.
* Bad, because more upfront design.

### Hard-code Bangladesh

* Good, because fastest initially.
* Bad, because country conditionals spread through every module; expansion becomes a rewrite.

### Per-country forks

* Bad, because divergent codebases, duplicated fixes, impossible to run multi-country tenants.

### Fully merchant-configured

* Bad, because merchants cannot be expected to configure tax rules, gazetteers or festival calendars.

## Implementation note (2026-12-02): country packs now exist in code

*This note records what the code does today. It does not change the decision above.* [ADR-0021](0021-payment-providers.md) needed the first pack
consumers, so a first slice of this ADR is built:

* **Where:** `services/core/internal/platform/countrypack` (one Go package with embedded data and table tests; not the proposed `<cc>/` directory per
  country, and not JSON / YAML files). Two packs exist: **`BD`** (Bangladesh) and **`INTL`**, the international default that every other ISO 3166-1
  country resolves to (with a few per-country currency, time-zone and locale defaults such as `AU` → AUD, `Australia/Sydney`, `en-AU`). `countrypack.Normalize`
  validates a country code against the 249 assigned codes; `platform.tenants.country` (default `BD`) is chosen at sign-up and read through the identity port
  `contracts.Workspace.Profile`, which returns the tenant's **`Pack`**. Modules ask the pack (`pack.OffersProvider`, `pack.DefaultCheckoutProvider`,
  `pack.OffersMethod`, `pack.BillingRail`), they do not branch on country codes.
* **What a pack carries today** (version `2026.12.0`): currency, time zone, locale, the **checkout payment providers** and **checkout methods** (default first)
  and the **Flow A billing rail and currency** (ADR-0021). `BD`: providers `[bkash]`, methods `[cod, bkash]`, billing by bKash in BDT, cash on delivery the default.
  `INTL`: providers `[stripe]`, methods `[card]`, billing by Stripe in USD (AUD for an Australian workspace). This is the **Wallets** row and a slice of the
  **Currency**, **Time** and **Language** rows of the table in the decision; the console reads it from `GET /v1/identity/me`, checkout for its payment choices and
  billing for the plan currency.
* **What is still not pack data:** the event calendar, phone and address models, tax rules, couriers, the BD chart-of-accounts template, shield priors and the
  voice locale remain in module code and settings (for example `books` `bdChart`, shield courier lists); `books__seed_chart_of_accounts` still never fires
  ([event catalog §4](../architecture/event-catalog.md)). The grep lint of the Confirmation section is not in place, so Bangladesh literals outside pack code
  are caught by review only. Moving those areas into the pack is future work under this ADR.
* **How to add a country:** the checklist is in the `countrypack` package comment (write or amend an ADR, add a pack literal, extend the table test, update the
  runbook); payment providers named in a pack must already exist as adapters of the `payment` integration kind.

## Implementation note (2026-12-02, v0.3): tax regimes per country

*A second dated note; it records what the code does and does not change the decision. The design is [ADR-0022](0022-tax-per-market-country-locked.md); the research behind it is in [`kb/legal/`](../legal/README.md).*

* **The Tax row of the table above is built, in a separate package.** Tax rules (rates, inclusive or exclusive prices, the Mushak-6.3 and "Tax invoice" particulars, registration statuses, rounding, effective-dated overrides) live in `services/core/internal/platform/taxpack`,
  keyed by **ISO country**, not inside the pack and not behind the sketched `pack.Tax().RulesAt(date)`. The pack only **names** the regime: `Pack.TaxRegime` is `BD_VAT` for `BD`, `AU_GST` for `AU` and `UNCONFIGURED` for every other country
  (`taxpack.CodeFor`). The regime follows the country, **not the pack**: Australia sits inside the `INTL` pack but has its own regime, and the `INTL` definition itself carries none. Consumers do not branch on country codes: they ask `contracts.TaxRegimes` (provided by books,
  with operator rate overrides) or `taxpack.For(country).At(date)`. Tax is also chosen by the workspace country **alone**, never by the pack's currency or billing rail, and the lock is enforced in the API, in the settings schema and in the database.
* **Two regimes exist** (`BD`, `AU`) and every other country resolves to the explicit `UNCONFIGURED` regime: no tax computed, loud warnings, nothing borrowed from another country. Data version `2026.12.0`; every value carries its source, confidence and `verified_by_adviser` (all false).
  Rates change by an operator override (books global setting `tax_rate_overrides`), regime structure by release. **How to add a country's regime:** [`runbooks/tax.md`](../runbooks/tax.md) §7 (in addition to the pack checklist in the `countrypack` package comment).
* **What else the Bangladesh pack gained** (pack version `2026.12.3`, founders' decision of 2026-12-02): **Nagad is a first-class wallet next to bKash** (checkout providers `[bkash, nagad]`, methods `cod, bkash, nagad`, billing providers `[bkash, nagad]`, both enabled by default), new fields
  `ProvidersEnabledByDefault`, `BillingProviders`, `BillingProvidersGated` and `TaxRegime`. This widens the **Wallets** row, which already named bKash and Nagad. See the ADR-0021 note of the same date.
* **Still not pack data:** the event calendar, phone and address models (since 2026-12-18 checkout's and sales' address and delivery model are, see the note of that date), couriers, the Bangladeshi chart-of-accounts template (its tax account *names* are now regime data: `TaxAccountNames`, so an Australian chart says "GST collected" and a chart of a country without a regime says "Tax collected (output)", BUG-0498), shield priors and the voice locale. The Bangladeshi
  advance-fee rules of the Digital Commerce Operation Guidelines are country-locked **shield settings** (`GET /v1/shield/compliance`), not pack data. The grep lint of the Confirmation section still does not exist: tax literals (`VAT15`, `GST10`, "Mushak") outside `taxpack`, migrations, seeds and tests are
  caught by review, while the tax-code lock itself is enforced by tests and database constraints.

## Implementation note (2026-12-03, v0.4): gated providers and methods for a dormant contingency

*A third dated note; it records the pack fields the Bangladesh card contingency ([ADR-0021 v0.4 note](0021-payment-providers.md)) added and changes no decision.*

* **Pack data can describe something that exists but is off.** Pack `BD` (version `2026.12.3.2`) lists `CheckoutPaymentProvidersGated = [sslcommerz]` and `CheckoutMethodsGated = [card]` (shopper side) and `BillingProvidersGated = [stripe]` (subscription side). A gated entry is **not** offered
  (`OffersProvider` is false, it is never in a default list or `ProvidersEnabledByDefault`, never the default) until a caller applies `Pack.WithCheckoutContingency()`, which **only `payments`** does, and only while the operator flag `payments.bd_card_contingency` is on for the workspace. Consumers (checkout, shield, the console) do not read the flag: they ask payments which providers are usable.
  `CheckoutContingency` reports that it was applied. `countrypack.ContingencyProviders()` names providers that some pack gates and none offers regularly, so a workspace of another pack never sees them (`INTL` gates nothing).
* **`BillingProvidersGated` was repurposed.** On 2026-12-02 it listed adapters awaiting a merchant account (empty after the Nagad decision). It now lists Flow A adapters of a dormant contingency: **never** one of `BillingRail`'s providers (`BillingProvidersOf` ignores them), offered only while billing's flag `billing.bd_card_contingency` is on. For `BD` the Stripe entry does not make Stripe a provider of the Bangladesh rail: the subscription **moves** to the card rail.
* **The pack is still data, and the gate is still one place per side.** Tests: `TestBangladeshCardContingencyIsGated`, `TestBangladeshSubscriptionCardContingencyIsGated`. Adding a second Bangladesh card gateway would be one adapter and one more gated pack entry.

## Implementation note (2026-12-18): an operator may narrow one workspace's pack, never widen it

*A fourth dated note (BUG-0481); it changes no decision of this ADR.* ADR-0021 §3's "ops can override per tenant" is built as the founders' default of
2026-12-18: `Pack.WithProviderOverride(keep)` keeps only the checkout providers the pack offers (contingency applied first) that the operator listed, in
the pack's order, and records the others in `CheckoutPaymentProvidersWithheld` (`WithholdsProvider`, `ProviderOverride`); methods served only by withheld
providers go too (cash on delivery stays). A name the pack does not offer is ignored, so an override can never give a workspace another country's rails:
changing the country is still the only way. Only `payments` applies it, from its per-workspace table `payments.provider_overrides`
([payments.md §15](../architecture/modules/payments.md)). Test: `TestProviderOverrideOnlyNarrowsThePack`.

## Implementation note (2026-12-18): the address and delivery model are pack data

*A fifth dated note (BUG-0490); it builds the "address model" of this ADR's title for checkout and sales, as the founders' default of 2026-12-18
under D-1097 (international checkout: built, behind the country pack).* Pack version `2026.12.18.1` adds `AddressModel` and `DeliveryModel`:
`BD` = `bd_district` + `bd_zones` (one of the 64 districts, a Bangladeshi mobile, the inside / outside Dhaka courier charges; unchanged), `INTL` (every
other country) = `international` + `merchant_shipping`: an international address (country, two lines, city, state / region, postcode, optional phone)
validated per country where the platform knows the rules (`internal/platform/addressform`; Australia: its 8 states and territories, a 4-digit postcode,
national phone numbers), and the merchant's own shipping (flat rate per order, free-over threshold, pickup), set by the merchant in sales. The contingency
and an operator's provider override never change the model. Consumers: checkout (the page, [checkout.md §3.6](../architecture/modules/checkout.md)) and
sales (pricing and validation, [sales.md §3.2.2](../architecture/modules/sales.md)). Adding a country's address rules is one `Rules` entry in
`addressform` (package comment); a country-specific delivery model would be a new `DeliveryModel` value. Test: `TestAddressAndDeliveryModelFollowThePack`.
Still not pack data: couriers, the phone model of crm contacts (a Bangladeshi mobile), shield's address-quality model (Bangladesh's gazetteer).

## More Information

* Related: ADR-0007 (money), ADR-0009 (Shield priors), ADR-0011 (languages), BUG-0009 (seasonal wrap).
* Decision log: D-020, D-024.
