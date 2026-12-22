---
status: "accepted"
date: 2026-12-02
accepted: 2026-12-02
decision-makers: ["Founders (the Owletly team)", "Platform architect"]
consulted: ["Books lead", "Billing lead", "Sales lead", "Checkout lead", "Ops lead", "Legal and tax research (kb/legal)", "Counsel (gating items in More Information)"]
informed: ["All engineers", "Product", "Finance"]
supersedes: []
superseded-by: ""
tags: [tax, vat, gst, country-packs, books, sales, billing, ops, revenue, compliance, bangladesh, australia]
---

# ADR-0022: Tax per market, country-locked — Bangladesh VAT, Australian GST and an explicit "unconfigured" regime, with rates as sourced, operator-editable configuration

> **Naming note (2026-12-04).** Written before the product was named Owletly ([ADR-0023](0023-rebrand-to-owletly.md), D-661 to D-664). Names and identifiers in this record were updated mechanically by the full rename ([ADR-0024](0024-full-rename-to-owletly.md), D-738); nothing else was edited. Older product names such as "Owletly books" or "Owletly closer" map to owlERP, owlKEEPER and the rest (glossary).

> **Not tax or legal advice.** This ADR records an engineering design. Every rate, rule and classification it mentions comes from
> [`kb/legal/`](../legal/README.md), which was researched by engineers and an AI assistant, not by a tax adviser, and has **not been reviewed by one**.
> The design makes it hard to apply the wrong country's tax and easy to correct a figure; it does not settle what the correct figure is.

> **Ownership note (2026-12-22, D-1675, [ADR-0028](0028-lumetrix-sole-owner.md)).** Decision 6 below taxes Owletly's own invoices by
> the *issuing entity's* country and names patiHash as the Bangladesh rail's issuer. Since 2026-12-22 **Lumetrix issues every rail**;
> the regime still follows the **rail** (BD VAT on the Bangladesh rail, AU GST on the international one — the country lock on
> `issuer_bd.country` / `issuer_intl.country` is untouched), the Mushak-6.3 seller is Lumetrix's legal name with its ABN (billing
> setting `issuer`) on invoices and on credit notes alike, and an optional Bangladesh collection agent appears only as a legal line on
> Bangladesh invoices and credit notes (setting `bd_collection_agent`; tests `TestBDInvoiceIssuerIsLumetrix`, `TestAgentLineOnlyWhenSet`).
> The revenue and tax reports carry one holder (`lumetrix`; `?holder=patihash` is a 400); the holder level is
> one row per currency. Gates G1, G2, G4 and the counsel items read "Lumetrix (Bangladesh rail)" where they say patiHash. Nothing else
> in this record was edited.

## Context and Problem Statement

On 2026-12-02, the day after [ADR-0021](0021-payment-providers.md) was accepted, the founders asked for four things in one request:

1. **Tax per market, country-locked.** A workspace's tax regime is fixed by its country; it can never apply another country's tax.
2. **Revenue shown as a total and categorised by holder account.** Owletly's own subscription revenue, per holder entity and settlement account
   (bKash and Nagad into patiHash, Stripe into Lumetrix), by currency, with a total in a reporting currency.
3. **The bKash subscription terms and the Bangladesh local laws that apply**, researched, cited and turned into product constraints.
4. **Move shield's advance fee onto the new payments integration** (ADR-0021 staged plan step 4; recorded in the dated note of that ADR).

Items 1 and 2 need one architectural decision, taken here. Item 3 is research ([`kb/legal/`](../legal/README.md)) whose constraints are implemented
as country-locked, sourced configuration by the same pattern. Item 4 changes no tax design and is recorded in ADR-0021.

What existed before this ADR (Genesis v0.1 and v0.2):

* `books` seeded **Bangladesh's VAT codes** (`VAT15`, `VAT5`, …, accounts named "VAT (Mushak)") into **every** workspace whatever its country, so an Australian
  merchant saw `VAT15`; the default rate (15 %) and `delivery_tax_bps` were Bangladeshi too (BUG-0507, BUG-0508, BUG-0509, BUG-0510).
* `sales` priced with banker's rounding and a tenant-level `default_tax_bps`, and labelled every tax `VAT<n>` (BUG-0511, BUG-0512).
* `billing` computed **no tax at all**: invoice lines were net prices and the issuer's `tax_id` was a setting (ADR-0021 counsel item 1, open).
* [ADR-0019](0019-country-packs.md) listed tax as pack data ("`pack.Tax().RulesAt(date)`") but nothing was built; its implementation note said tax rules were still in module code.
* Owletly's own revenue could be read only invoice by invoice; nothing answered "how much did each legal entity and each settlement account collect, net of tax".

How do we make every tax computation, code, document title and report follow the workspace's country (and, for Owletly's own invoices, the **issuing entity's** country),
without encoding a legal conclusion nobody has checked, with rates that change every budget, and without ever rewriting an issued document?

## Decision Drivers

* **The founders' lock:** a workspace can never apply another country's tax, whatever its currency, billing rail or merchant settings, and a mistake in one layer must be caught by another.
* **No unchecked legal conclusions.** Every rate and rule carries its source (URL or section), the date checked, a confidence level and `verified_by_adviser` (false until an adviser signs off);
  a low-confidence value never drives a hard block (`kb/legal/README.md`).
* **Tax changes.** Bangladesh changed VAT rules twice in 2025–2026 (online sales 5 % → 15 %; quarterly returns introduced and reversed on 14 Oct 2026). Rates must be effective-dated data an operator can correct without a deploy.
* **Issued documents are immutable** ([ADR-0008](0008-immutable-double-entry-ledger.md); a Mushak-6.3 has a serial per fiscal year): a rate change never rewrites a posted entry or an issued invoice.
* **Two different taxpayers.** A merchant's VAT/GST on its own sales follows the *merchant's* country; the VAT/GST on Owletly's subscription follows the *issuing entity* (patiHash or Lumetrix) with the customer's country choosing the rule.
* **Platform-tier billing** must not read a tenant's pack to find its own issuer's regime, and no module may read another module's tables.
* **One deployment, many countries,** and AI-assisted or hurried code will forget a check: the database must refuse what the code forgets ([ADR-0003](0003-postgres-schema-per-module-forced-rls.md) spirit).
* **Reuse before rebuild:** books' tax table and `tax_rate_bps`, sales' `tax_rate_bp`, settings with JSON Schema validation and audit in ops, country packs, integer minor units ([ADR-0007](0007-money-integer-minor-units.md)).
* **Honest numbers:** the two holder entities are different legal entities in different countries; their revenue and tax are never netted.

## Considered Options

*Where the tax rules live*

* **T1.** Inside the country-pack package, as ADR-0019 first sketched (`pack.Tax().RulesAt(date)`).
* **T2.** A **pure platform package keyed by ISO country** (`internal/platform/taxpack`); the pack only *names* the regime.
* **T3.** Merchant-configured tax codes and rates (the Genesis behaviour: each books company edits its own).
* **T4.** An external tax engine or service per market.

*How the lock is enforced*

* **L1.** Application checks only.
* **L2.** Application checks **plus** the settings JSON Schema **plus** database triggers and CHECK constraints.

*How a rate changes*

* **R1.** Constants in code (a release per rate change).
* **R2.** **Operator overrides** in a global setting, validated by a generated JSON Schema, effective-dated, each citing a source.
* **R3.** A new platform table of dated rates.

*A country with no regime*

* **U1.** Fall back to the default country's regime (Bangladesh), or to the Stripe account's (Australia).
* **U2.** Refuse sign-up from such countries.
* **U3.** An explicit **`UNCONFIGURED` regime**: no tax computed, loud warnings, nothing borrowed.

*Whose tax is on Owletly's own invoice (Flow A)*

* **F1.** The customer's country (destination).
* **F2.** The **issuing entity's** country; the customer's country only chooses the domestic or the foreign rule.

*Revenue reporting*

* **V1.** One total in one currency.
* **V2.** Levels that always reconcile — settlement account, holder entity, currency — net of tax, plus a converted total labelled a management view.

## Decision Outcome

Chosen: **T2 + L2 + R2 + U3 + F2 + V2**. *Constraint ids (`C-LOCK-n`, `C-BD-n`, `C-AU-n`, `C-REV-n`) are those of [`tax-per-market.md`](../legal/tax-per-market.md) §6. Accepted 2026-12-02 by the founders for implementation. It is built and tested in simulator mode against local databases and fakes. Every rate and rule in the product is
`proposed` (researched, not adviser-verified); issuing live tax invoices, filing and any statement to customers about tax stay gated on the counsel items in More Information.*

```mermaid
flowchart LR
    country["platform.tenants.country<br/>ISO 3166-1 alpha-2"]
    pack["country pack<br/>Pack.TaxRegime names the regime"]
    taxpack["internal/platform/taxpack<br/>BD_VAT, AU_GST, UNCONFIGURED<br/>rates, rules, provenance"]
    ov["books global setting<br/>tax_rate_overrides<br/>sourced, effective-dated"]
    port["contracts.TaxRegimes<br/>provided by books"]
    books["books<br/>codes, documents, seeds"]
    sales["sales<br/>pricing, rate codes"]
    checkout["checkout<br/>tax label"]
    billing["billing<br/>Owletly invoices by issuer"]
    ops["ops<br/>revenue and tax reports"]
    country --> pack
    pack --> taxpack
    ov --> port
    taxpack --> port
    port --> books
    port --> sales
    port --> billing
    sales --> checkout
    billing --> ops
```

1. **One selector: the workspace's country.** `platform.tenants.country` (through `contracts.Workspace`, [ADR-0019](0019-country-packs.md)) selects the regime. `countrypack.Pack.TaxRegime`
   carries its code (`taxpack.CodeFor`): **`BD` → `BD_VAT`**, **`AU` → `AU_GST`**, **every other ISO country → `UNCONFIGURED`**. The regime follows the **country, not the pack** (Australia sits inside the `INTL` pack, D-510).
   It is never chosen by the currency (a Bangladeshi workspace selling in USD still has Bangladeshi VAT), the billing rail or a merchant setting.

2. **The engine is a pure platform package** (`internal/platform/taxpack`; no I/O; imports only `apperr`). A `Regime` has a code, country, status (`proposed`, `active` = adviser-reviewed, `unconfigured`), a version (built-in data `2026.12.0`),
   the tax name ("VAT" / "GST" / none), the registration facts (ID label BIN or ABN, statuses with their default codes, threshold), the consumer price default (tax-inclusive in both), rounding (mode and level), the rate codes
   (code, scope sales or purchase, treatment, `rate_bps`, chart account, return labels, seed flag) and the invoice rules (title, form, buyer-detail threshold, required fields, numbering, footer). **Every value carries
   provenance** — source URL, source reference, `verified_at`, confidence (`high` / `medium` / `low`), `verified_by_adviser`. Built-in data is seeded from the research ([`tax-regimes.proposed.json`](../legal/tax-regimes.proposed.json));
   `TestParityWithResearchJSON` fails when the Go data and the research file differ.

   | Regime | Codes (all `Seed`ed into the workspace's books) | Registration statuses (merchant-declared) | Document | Rounding |
   |---|---|---|---|---|
   | `BD_VAT` | sales `VAT15 VAT7_5 VAT5 VAT0 VATEX`, purchase `VAT15P VAT7_5P VAT5P VATEXP` | `below_enlistment`, `enlisted_turnover_tax`, `registered_vat`, `registered_startup_exempt` | "Tax Invoice" / কর চালানপত্র, **Mushak-6.3** (credit note 6.7); buyer BIN and address above Tk 25,000 | half up, per line |
   | `AU_GST` | sales `GST10 GST_FREE GST_EXPORT INPUT_TAXED`, purchase `GST10P GST10_CAP GST_FREE_P` | `not_registered`, `registered_gst` | "Tax invoice"; buyer identity or ABN at A$1,000 or more | half up, per document (ATO total invoice rule) |
   | `UNCONFIGURED` | none | none | "Invoice" plus the footer "No tax has been calculated on this document…" | not applicable |

3. **The lock is enforced in four independent layers** (a bug in one is caught by the next):
   1. **API.** `books` refuses to create or use a code of another country (422 `tax_country_locked`; `tax_regime_unconfigured` where no regime exists; `tax_rate_locked` for a rate other than the regime's);
      `sales` refuses a priced line whose rate is not one of the regime's sales rates in force (422 `tax_country_locked`); `billing` checks the chosen code against the issuer's effective regime.
   2. **Settings schema.** The operator override schema is *generated from the registry*: each country lists only its own codes, a 0 % code stays 0, a taxable code stays above 0 and a changed rate must cite a source;
      billing's `tax.rules.<country>.*_code` enums list only that country's codes, so `GST10` under Bangladesh is refused at write time (400) and re-checked at read time (503 `billing_settings_invalid`).
   3. **Database.** `books.taxes.country` always equals its company's country (trigger `taxes_country_guard`); invoice and journal lines may only reference a tax of their company's country (triggers
      `invoice_lines_tax_country`, `journal_lines_tax_country`; SQLSTATE `BK006` → 422); a CHECK (`taxes_regime_code_country`) allows the built-in Bangladeshi codes only in `BD` and the Australian ones only in `AU`.
      Reversal entries may mirror a now-locked code (they remove tax, they never charge it).
   4. **Migration backfill.** Books migration 0005 gave every existing code a country, aligned `books.companies.country` with the workspace country and **archived and locked** the Bangladeshi codes that had been seeded into
      non-Bangladeshi workspaces (D-514).

4. **Merchant side (Flow B): books, sales, checkout.** `books` seeds the regime's codes at provisioning (none for `UNCONFIGURED`; the AU chart names accounts 2210 / 1170 "GST collected" / "GST paid") and holds the company's
   registration (`legal_name`, `tax_id` = BIN or ABN, `tax_status`, `address`; `PATCH /v1/books/company`). A declared status picks the default code (Bangladeshi `registered_vat` → `VAT15`; Australian `registered_gst` → `GST10`);
   a status that charges nothing (`below_enlistment`, `enlisted_turnover_tax`, `not_registered`) yields no tax and refuses taxable sales codes (C-AU-4); an undeclared status keeps the pre-lock behaviour (D-515).
   Customer documents carry a computed `tax_document` block (title, form, issuer and buyer identifiers, totals per code, required fields, what is missing, warnings, provenance). `sales` takes `vat_inclusive`, `default_tax_bps`, rounding
   and the per-line `tax_code` (`VAT15`, `GST10`, `NO_TAX`…) from the workspace's regime; `checkout` adds the regime's `tax_label` ("VAT", "GST" or none) to every totals object (the checkout app does not use it yet, see Consequences).
   `GET /v1/books/tax-regime` shows a workspace's position, code states and rate drift. Port: `contracts.TaxRegimes` (provided by books: `Workspace`, `Registry`).

5. **Rates are sourced, effective-dated, operator-editable configuration, never merchant-editable.** Built-in data plus the **global-layer** books setting `tax_rate_overrides` (`{"BD": {"VAT15": {"rate_bps": …, "effective_from": …,
   "source_url": …, "verified_at": …, "confidence": …, "verified_by_adviser": false}}}`); tenant-layer values are ignored (D-511). A changed rate must cite `source_url` or `source_ref`; before `effective_from` the built-in rate applies;
   a changed rate is `verified_by_adviser: false` until the operator states otherwise. Merchants choose among their regime's codes and may archive codes they do not use; they cannot edit a statutory rate or add a foreign code.
   Documents snapshot the regime, version, code and rate they were issued under, so a rate change never rewrites an issued invoice or a posted entry (C-LOCK-3).

6. **Owletly's own invoices (Flow A) are taxed by the issuing entity's country** (F2). The rail fixes the issuer — patiHash on the bKash and Nagad rail (`issuer_bd`, country `BD`, schema-locked), Lumetrix on the Stripe rail
   (`issuer_intl`, country `AU`) — and the issuer's country fixes the regime; the customer workspace's country only chooses *domestic* or *foreign*:

   | Issuer (holder) | Customer | Code (operator setting) | Default |
   |---|---|---|---|
   | patiHash, regime `BD_VAT` | Bangladesh | `tax.rules.BD.domestic_code` ∈ `VAT15`, `VAT5`, `VATEX` (C-BD-6) | `VAT15` (a registered person may always pay 15 %, s.15(3)); "Tax Invoice", Mushak-6.3 |
   | patiHash | any other country | — | **refused**, 422 `billing_country_locked` |
   | Lumetrix, regime `AU_GST` | Australia | `tax.rules.AU.domestic_code` | `GST10`; "Tax invoice" |
   | Lumetrix | outside Australia, business, no Australian establishment | `tax.rules.AU.foreign_code` | `GST_EXPORT` (0 %, s.38-190 item 2) — only with a declared business status and a tax ID, or an operator review |
   | Lumetrix | outside Australia, evidence missing or an Australian establishment | `tax.rules.AU.foreign_fallback_code` | `GST10` (C-AU-3) |
   | Lumetrix | a consumer outside Australia | — | held: 422 `tax_review_required` until ops runs `billing.review_tax_profile` |
   | Lumetrix | Bangladesh | — | **refused**, 422 `billing_country_locked` |

   An issuer **not registered** for VAT/GST (`issuer_*.tax_registered = false`) issues a plain "Invoice" with no tax; an issuer country with no regime is `UNCONFIGURED`. Prices are declared net or gross per currency
   (`tax.price_basis`: BDT and AUD inclusive, USD exclusive by default). Invoices carry `net_minor + tax_minor = amount_minor` (a database CHECK), per-line code, rate and tax, and a frozen `tax` snapshot; invoices issued before
   0.2 are `tax_status: legacy` and untouched. Bangladeshi invoices are numbered **per fiscal year** (July–June). A customer that is a **VAT withholding entity** (any limited company, or turnover of Tk 10 crore or more) pays
   `amount_due = total − VAT` and the withheld VAT is `vds_status pending` until the Mushak-6.6 certificate is recorded: the invoice is `paid`, the VAT part is never dunned and revenue counts it as paid VAT (C-BD-3, D-526, BUG-0496).
   Refunds are recorded as **credit notes** (Mushak-6.7 fields for Bangladesh, gapless numbers, tax effect pro rata). On the Stripe rail billing creates one Stripe **tax rate** per (regime, code, rate, inclusive) and mirrors the tax
   from verified `invoice.*` webhooks.

```mermaid
sequenceDiagram
    autonumber
    participant M as Merchant (withholding entity)
    participant B as billing (issuer patiHash)
    participant P as bKash or Nagad
    M->>B: tax details: legal name, BIN, withholding entity
    B->>B: invoice issued in full, vds_withheld = its VAT, vds_status pending
    B-->>M: pay link for amount_due = total minus VAT
    M->>P: pays the net amount
    P-->>B: verified capture equal to amount_due
    B->>B: invoice paid, no dunning on the withheld VAT
    M->>B: Mushak-6.6 certificate number and date, later
    B->>B: vds_status received
```

7. **Revenue is reported on two levels that always reconcile, net of tax** (founders' request 2). Every invoice is collected into a **settlement account**, each account is held by one **holder entity**:

   | Settlement account | Holder entity | Rail |
   |---|---|---|
   | bKash merchant account (`bkash`) | patiHash — Bangladesh (`patihash`) | Bangladesh |
   | Nagad merchant account (`nagad`) | patiHash (`patihash`) | Bangladesh |
   | Stripe account (`stripe`) | Lumetrix — Australia (`lumetrix`) | international |

   `contracts.Billing.Revenue` (ops: `GET /ops/v1/billing/revenue`, CSV with `?format=csv`) groups account × currency × plan × month (in the holder's time zone), then account × currency, holder × currency (the sum of its accounts),
   and currency (the sum of the holders). Figures: invoiced, collected (cash received = total − withheld VAT), VAT withheld at source, tax collected, refunded, outstanding and **net revenue excluding tax** — output VAT/GST is the issuer's
   liability, never revenue (C-REV-1). MRR and ARR are per holder (a Bangladeshi payer chooses bKash or Nagad at each payment). Tax per **holder × regime × currency** is never netted across regimes and never split by account (C-REV-2).
   The **total** in a reporting currency (`reporting.currency`, default USD) converts each account × currency at the latest rate of billing's dated FX table on or before the end date, lists the rates used, **names any currency without a rate and
   marks the report incomplete**, is summed upwards without rounding drift and is labelled a **management view (not statutory)**. A `reconciliation {balanced, checked, mismatches}` block re-checks every level; `balanced: false` is a defect.
   `GET /ops/v1/billing/tax-summary` gives the filing-support view (holder × regime × code × currency × month; **not a return**). Both need `ops.billing.read` (read-only operators have it).

```mermaid
flowchart BT
    rows["rows: account x currency x plan x month"]
    acct["by account: bKash patiHash, Nagad patiHash, Stripe Lumetrix"]
    holder["by holder: patiHash, Lumetrix"]
    cur["by currency: BDT, AUD, USD"]
    total["total in the reporting currency<br/>management view, not statutory"]
    rows --> acct
    acct --> holder
    holder --> cur
    cur --> total
    chk["reconciliation re-checks every arrow<br/>balanced false is a defect"]
    chk -.-> total
```

8. **`UNCONFIGURED` is explicit and loud.** A workspace in a country without a regime computes **no tax** (rate 0), cannot create tax codes, titles its documents "Invoice" with the footer
   "No tax has been calculated on this document. Tax rules for {country} are not configured in Owletly.", shows the console banner and logs an ops alert; the regime of another country is never borrowed. This is a product-safety default,
   **not a legal conclusion** that no tax is due. Adding a country is a code change plus an ADR amendment ([`runbooks/tax.md`](../runbooks/tax.md) §7); operators cannot add regimes through settings.

9. **The same pattern holds Bangladeshi law that is not tax.** Shield's advance-fee rules (cap when goods are not ready to ship, refund clock, hand-over hours, Bangla disclosures) are **country-locked, operator-editable settings with source,
   access date and `verified_by_advisor: false`**, enforced for Bangladeshi workspaces only; bKash and Nagad terms live in billing settings (`bkash`, `nagad`) with `source_note` and `verified_by_adviser`. See the
   [ADR-0021 implementation note](0021-payment-providers.md) and [`shield.md`](../architecture/modules/shield.md) §3.1.

### Consequences

* Good, because the founders' lock holds in four layers: an AI-written or hurried change cannot put a Bangladeshi code into an Australian workspace without the database refusing it.
* Good, because every number the product uses names its source and whether an adviser verified it, so nothing reads as settled that is not.
* Good, because a statutory change is a sourced settings edit with an effective date, not a deploy, and cannot rewrite what was already issued.
* Good, because Owletly's own VAT/GST follows the legal issuer, which lets patiHash's Bangladeshi VAT and Lumetrix's Australian GST be reported separately and never netted.
* Good, because the second and third countries are a data file, a pack entry, a migration list and tests (§7 of the runbook), not changes across fifteen modules.
* Bad, because **there is no operator tool yet to migrate stored company tax codes after a rate change**: books codes keep the rate they were created with (`drift` is reported by `GET /v1/books/tax-regime`), while billing and
  sales follow the regime's rate in force. Until the migration action exists a rate change needs a books-team migration (C-LOCK-3, [`books.md`](../architecture/modules/books.md) §12).
* Bad, because **changing a workspace's country after taxed documents exist is not guarded** (C-LOCK-5): the company keeps its old country until migrated and its lines then refuse the old codes (BK006), but no audited cut-over action
  exists.
* Bad, because rounding is implemented twice (`taxpack` half-up on the tax amount; books' own `ComputeLines` rounds the net when splitting inclusive prices, D-518); they agree on every tested case, not by construction.
* Bad, because **only two regimes exist** and everything else is `UNCONFIGURED`: a merchant in India or the UAE gets no tax computed and a banner until an adviser-backed regime is added.
* Bad, because Stripe subscriptions keep the tax rate they were created with: after a rate change, merchants must re-subscribe or an operator must update the subscription's tax rate in Stripe.
* Bad, because **every rate is unverified** and the verification gate is procedural (runbook checklist and visible warnings), not a code block: blocking invoices on a flag would suspend billing for everyone, so the safeguard is a
  conscious go-live decision.
* Bad, because **the checkout app still prints a hard-coded "Prices include VAT."** (`apps/checkout/src/checkout/copy.en.ts`) although the API now sends the regime's `tax_label`: an Australian shopper sees "VAT" until the app reads the label.
* Neutral, because there is a new port (`contracts.TaxRegimes`), a new platform package and one new ops permission (`ops.billing.read`); the module count stays 15.

### Confirmation

Tests (`services/core/internal/...`; `OWLETLY_TEST_DATABASE_URL` for the database ones), by behaviour:

| Behaviour | Test |
|---|---|
| The regime follows the country alone (a BD workspace in USD stays `BD_VAT`; an AU workspace billed in USD stays `AU_GST`; any other country is `UNCONFIGURED`) | `platform/taxpack` `TestForCountryLock`; `platform/countrypack` `TestTaxRegimeFollowsCountry`; `modules/books` `TestSignupCountrySelectsTheTaxRegime` |
| Another country's code is refused by the API, the settings schema and the database | `taxpack` `TestCheckCode`; books `TestTaxCountryLockBangladesh`, `TestTaxCountryLockAustralia`, `TestReviewDeliveryTaxIsCountryLocked`, `TestTaxCountryMigrationBackfill` (a pre-lock database), `TestMigrationCodeListsMatchTaxpack`; sales `TestReviewPricingRefusesRatesOutsideTheRegime`; billing `TestTaxCountryLock`, `TestSettingsRefuseForeignTaxCodes` |
| Overrides are country-locked in the schema, sourced, effective-dated, tenant layer ignored | `taxpack` `TestOverrides`, `TestOverridesSchema`; books `TestTaxRateOverrides` |
| Go regime data equals the research file | `taxpack` `TestParityWithResearchJSON` |
| `UNCONFIGURED` computes nothing and creates no codes; non-registered merchants never issue tax documents or zero-rated codes (C-AU-4) | books `TestTaxUnconfiguredCountry`, `TestReviewUnregisteredMerchantsGetNoZeroRateCode`; sales `TestPricingFollowsTheTaxRegime`, `TestReviewUnregisteredMerchantLinesAreNotZeroRated`; billing `TestTaxDecisionUnregisteredAndUnconfiguredIssuers` |
| Mushak-6.3 and AU tax-invoice documents; issued documents keep their regime; locked codes still reverse and credit | books `TestTaxDocumentMushak63`, `TestLockedCodesStillReverseAndCredit`, `TestPreLockCompanyGetsItsRegimeCodes`; billing `TestLegacyInvoicesUntouched` |
| Rounding (A$10.05 ex GST → A$1.01), inclusive and exclusive prices | `taxpack` `TestRoundingModes`, `TestComputeTable`; billing `TestTaxedLinesInclusiveExclusiveRounding`; books `TestBooksComputeMatchesTaxpack` |
| Flow A by issuer and customer country, buyer-detail thresholds, fiscal-year numbering | billing `TestTaxDecisionPerIssuerCustomerPair`, `TestBDInvoicesCarryVAT`, `TestInternationalCustomersTax`, `TestBuyerDetailsThresholds`, `TestBuyerDetailsRequiredAboveThreshold`, `TestInvoiceNumberFiscalYear` |
| VAT withheld at source never dunned; credit notes pro rata; Stripe tax rates and mirrored tax | billing `TestVATWithheldAtSource`, `TestRefundsAreCreditNotes`, `TestProRataTaxAndProviderTax`; `integrations/payment` `TestStripeTaxRatesOnSubscriptionCheckout`, `TestStripeInvoiceWebhookCarriesTax`, `TestSimulatorAppliesTaxRates` |
| Revenue levels reconcile, FX conversion, net of tax, MRR uses the price not the taxed total | billing `TestBuildRevenue`, `TestFXRates`, `TestFXRateActions`, `TestReviewSubscriptionAmountIsThePriceNotTheTaxedTotal`; ops `TestOpsBillingRevenueAndTaxSummary` |
| Bangladeshi workspaces choose bKash or Nagad; each wallet is its own settlement account of the one holder Lumetrix (ADR-0028) | billing `TestRailsProvidersAndHolders`, `TestBDWorkspacesChooseBkashOrNagad`, `TestNagadPaysIntoOwletlyNagadAccount`, `TestRevenueHasOneHolder` |
| Checkout names the country's tax; advance-fee rules apply to Bangladeshi workspaces only | checkout `TestQuoteNamesTheCountrysTax`; shield `TestAdvanceFeeRulesAreCountryLocked`, `TestAdvanceRulesAreCountryLocked` |
| Frontends render the position and the reports | vitest: `apps/console/src/modules/billing/lib/tax.test.ts`, `apps/console/src/modules/books/lib/tax.test.ts`, `apps/ops/src/lib/taxRegimes.test.ts`, `apps/ops/src/lib/revenue.test.ts`, `packages/sdk/src/modules/billing.test.ts` |

Review checklist items (not yet automated; a lint is proposed in [`kb/README.md`](../README.md) §7): a module that computes, labels or stores tax goes through `contracts.TaxRegimes` or `taxpack`, never through a literal `VAT15` /
`GST10` / "Mushak" outside `taxpack` data, migrations, seeds and tests; every new regime value has a source, a confidence and `verified_by_adviser: false` until the Counsel status table of the research names a reviewer.

**Gate before live tax invoices:** the counsel items below are closed for the rail (or the founders record, in the logbook, that they go live on the documented defaults at their own risk), the issuer registration is entered
(`issuer_bd.registration_id` / `issuer_intl.registration_id`, `tax_registered`), and the go-live checklist in [`runbooks/tax.md`](../runbooks/tax.md) §10 is complete.

## Pros and Cons of the Options

### T1. Tax inside the country-pack package

* Good, because ADR-0019 already proposed it and a pack would own every country fact.
* Bad, because **billing taxes by the issuing entity, not by a tenant's pack**, and Australia is a *country* inside the `INTL` pack: a regime keyed by pack could not tell Lumetrix's Australian GST from a country with no regime at all.
* Bad, because tax data, computation and overrides would bloat a package that selects rails and defaults.

### T2. A pure platform package keyed by country (chosen)

* Good, because books, sales, checkout and billing share one rate table and one rounding implementation, and the package stays dependency-free and testable as data.
* Good, because the pack only *names* the regime, so country-pack and tax can change at different speeds (pack version `2026.12.3`, tax data `2026.12.0`).
* Bad, because there are now two country-keyed tables to keep consistent (a test checks `CodeFor` against the pack).

### T3. Merchant-configured tax codes

* Good, because it is what Genesis did and needs no code.
* Bad, because a merchant can then apply any country's rate, which is exactly what the founders ruled out; most merchants cannot be expected to know the statutory rates.

### T4. An external tax engine

* Good, because a provider could cover many countries and keep rates current.
* Bad, because it was **not evaluated for Bangladesh** (no research done; nothing here asserts what any provider supports), it adds a vendor, cost and a data flow to Owletly's own invoices, and it hides the sourcing the
  founders asked to see. Not rejected for good: US-style sales-tax nexus may need one later, as an adapter behind the same regime port.

### L1. Application checks only

* Good, because simple.
* Bad, because one missed check reintroduces BUG-0507-style leaks silently in a ledger that is immutable. Rejected.

### L2. API, schema, database (chosen)

* Good, because each layer catches a different failure (a caller, an operator edit, a direct write or a stale code after a country change).
* Bad, because four places must change when a country is added; one migration test (`TestMigrationCodeListsMatchTaxpack`) fails when the lists drift.

### R1. Rates as constants

* Good, because auditable in Git.
* Bad, because every budget (June, in Bangladesh) becomes an emergency release. Rejected.

### R2. Operator overrides in a global setting (chosen)

* Good, because ops already edits, audits and validates module settings; no platform migration was needed; the generated schema carries the lock.
* Bad, because **one override per code**: a second change replaces the first, so a backdated document in the first window would use the built-in rate; the built-in data must be updated in the next release (runbook §4).

### R3. A new table of dated rates

* Good, because a proper history of every rate.
* Bad, because it needs a platform migration and an editor beyond ops settings; deferred until a third country makes the settings approach awkward.

### U1. Fall back to Bangladesh or Australia

* Good, because documents always show a tax.
* Bad, because it silently charges a Kenyan merchant's customers Bangladeshi VAT: a legal and reputational error that looks official. Rejected.

### U2. Refuse sign-up

* Good, because it avoids the question.
* Bad, because it contradicts ADR-0019's goal (any country is a pack away) and Owletly can still serve a merchant who files its own tax. Rejected.

### U3. `UNCONFIGURED` (chosen)

* Good, because it is honest: no tax computed, a banner, an ops alert, a plain "Invoice", and an explicit step to configure a country.
* Bad, because a merchant who ignores the banner issues documents with no tax; the footer and banner say so, the merchant stays responsible for its own tax.

### F1. Tax by the customer's country

* Good, because it matches destination-based consumption taxes.
* Bad, because Owletly cannot compute 100+ customer-country regimes, and the *supplier's* registration decides whether it may charge tax at all. Reverse charge by the customer is left to the customer.

### F2. Tax by the issuing entity (chosen)

* Good, because it matches the legal invoice (patiHash issues Mushak-6.3, Lumetrix issues tax invoices) and keeps the two entities' tax separate.
* Bad, because Lumetrix's foreign-customer rules (export evidence, Australian establishment, consumers) need adviser confirmation, so those paths default to the cautious side and hold consumers for review.

### V1. One total

* Good, because it is the simplest report.
* Bad, because it nets two legal entities and two tax regimes and hides which account collected what. Rejected.

### V2. Reconciling levels plus a labelled management total (chosen)

* Good, because it answers "how much, where, in whose name, net of tax" and proves the levels add up.
* Bad, because the converted total depends on operator-entered FX rates; a missing rate marks the report incomplete rather than guessing.

## Implementation note (2026-12-03, v0.4): one deliberate exception to "the rail fixes the issuer" (the Bangladesh card contingency)

*A dated note. It records what the code does after the founders' decisions D-585 and D-586 and changes no option above. Design: [`modules/billing.md`](../architecture/modules/billing.md) §3.10; ADR-0021's [v0.4 note](0021-payment-providers.md); research [`integrations/stripe-bd-cardholders.md`](../architecture/integrations/stripe-bd-cardholders.md). Not tax advice: nothing here is verified by an adviser.*

* **The lock stays, with one built-in exception, dormant.** Decision 6 (F2) says Owletly's own invoices are taxed by the **issuing entity's country**, and the rail fixes the issuer; a Bangladeshi workspace is issued by patiHash, so a Bangladeshi invoice never carried Australian GST. While the operator flag `billing.bd_card_contingency` is on, a Bangladeshi workspace
  may pay its Owletly subscription by card; its subscription then **moves to the Stripe rail** and Lumetrix issues it (D-609). The tax decision (`decideTax` with `CardContingency`) relaxes the lock for **exactly one pair: an international issuer with a Bangladeshi customer**, and only for a checkout started under the switch or a subscription already marked `bd_card`. Never the reverse (a Bangladeshi issuer with a customer elsewhere stays refused), never another country.
  The books lock (`BK006` triggers, `taxes.country`) is untouched: the merchant's own books stay Bangladeshi VAT.
* **Gate G3 applies in its strict form.** The contingency invoice is `GST_EXPORT` (0 %) **only** with documented evidence: a declared business, its tax id (the BIN; buyer details required on the invoice) and no Australian establishment, or an operator review (`billing.review_tax_profile`). **Without the evidence the purchase is held for review (422 `tax_review_required`), never taxed with the domestic `GST10` fallback** (D-610).
  Every contingency invoice's frozen tax snapshot carries the warning that the treatment awaits counsel and the adviser. Gate G3 now also depends on [legal §8 Q14](../legal/bangladesh-payments-and-bkash.md) (does Lumetrix acquire a Bangladeshi obligation) and on the VAT on imported services the buyer's bank may deduct (legal §4.8); a card payment is also a cross-border payment whose Bangladesh Bank limits are counsel's.
* **Why the subscription moves rather than a BDT invoice being paid by card (D-609, D-611).** A patiHash BDT invoice collected into Lumetrix's Stripe account would break the rule that an invoice's holder is its rail's issuer (an intercompany receivable, BD VAT on money received offshore by another entity). Moving the whole subscription keeps one entity per invoice, so tax, issuer and revenue-holder attribution (decision 7) stay correct by construction.
* **Revenue report unchanged.** A card-contingency subscription reports under settlement account `stripe` and holder `lumetrix`, in USD, net of GST, and the levels still reconcile. Merchants on the card rail are counted in ops' contingency panel (`billing.card_rail_workspaces`).
* **Not changed:** the Bangladeshi and Australian regimes and codes, the `UNCONFIGURED` regime, rate overrides, the Bangladeshi invoice sequence (`OWL-BD-…`; card invoices use `OWL-INT-…`), and the counsel gates G1 to G7. Nothing moves real money: live use needs `billing.live_mode` **and** counsel's recorded clearance.

## More Information

**Counsel items that gate this ADR** (it asserts no legal conclusion on any of them; each names what the product does until it is answered; the questions are in [`tax-per-market.md`](../legal/tax-per-market.md) §9
and [`bangladesh-payments-and-bkash.md`](../legal/bangladesh-payments-and-bkash.md) §8; the encoded default is always the conservative one):

| # | Open question | Default until answered | Where it is encoded | Research |
|---|---|---|---|---|
| G1 | The service code and rate for Owletly's subscription supplied by patiHash to Bangladeshi businesses (standard 15 %, ITES 5 %, or exempt as a registered startup) and whether the customer must withhold at source | `VAT15`, which cannot under-collect; `VAT5` and `VATEX` selectable by operators only | billing `tax.rules.BD.domestic_code` | tax-per-market U1, U2, U3; BD Q9, Q11 |
| G2 | Whether patiHash is VAT-registered (BIN) and may issue Mushak-6.3 electronically from billing; what happens to limited-company customers while it is not | issuer warns until `registration_id` is set; `tax_registered = false` gives a plain "Invoice" | billing `issuer_bd.*` | BD Q10; tax-per-market §9.2 |
| G3 | Lumetrix's GST registration, the export treatment for businesses abroad and the evidence to keep; obligations toward overseas consumers | `GST_EXPORT` only with a declared business, a tax ID and no Australian establishment; consumers abroad held for review | billing `tax.rules.AU.*`, `tax_profiles` | tax-per-market U7–U9, §9.12–§9.14 |
| G4 | How revenue is attributed, shared and reported between patiHash (Bangladesh) and Lumetrix (Australia), and what a combined "Owletly total" may be called | per-holder, per-account, never netted; the converted total is a management view | billing revenue report | BD Q13; ADR-0021 counsel items 1–2 |
| G5 | Merchant-side defaults: 7.5 % trading stage versus 15 %, delivery-charge treatment, buyer credit on truncated rates, return periodicity | merchants choose their code; delivery untaxed unless a regime sales rate and a charging status; `VAT7_5P` / `VAT5P` low confidence | books and sales defaults | tax-per-market U4–U6, U10 |
| G6 | Every rate and rule still has `verified_by_adviser = false` | visible on invoice snapshots, ops Tax page and billing health (`tax_setup_warnings`) | taxpack `Provenance` | both documents' *Counsel status* tables (empty) |
| G7 | bKash and Nagad merchant terms for subscription collection and for platforms; **Nagad's terms were not researched** | pay link per cycle; Nagad limits, refund window and fees are unset configuration with `verified_by_adviser: false` | billing settings `bkash`, `nagad` | BD §3, Q4, Q6; founders' question |

**Staged status.** Built: engine, lock, merchant side, Flow A tax, revenue and tax summary, ops pages (Revenue, Tax), console pages (Tax details, tax document panel), checkout label. **Not built:** the migration of stored company
codes after a rate change, a guarded country change (C-LOCK-5), the threshold monitor (Tk 30 lakh and 50 lakh; A$75,000), Mushak-9.1 and BAS exports, the Mushak-6.3 PDF, turnover-tax invoice (Mushak-6.9), non-creditable GST, an ops list of
workspaces in `UNCONFIGURED` countries, a randomised property test for rounding.

**Note (2026-12-13, BUG-0549).** The Consequences bullet on the checkout app's hard-coded "Prices include VAT." no longer
holds: the checkout and status pages name the tax from `totals.tax_label` ("Prices include GST." in Australia), add a
line for a tax added on top of the prices, and show nothing where no tax is computed ([`checkout.md`](../architecture/modules/checkout.md) §11).

**Related:** [ADR-0007](0007-money-integer-minor-units.md) (money), [ADR-0008](0008-immutable-double-entry-ledger.md) (ledger), [ADR-0012](0012-integration-ports-and-simulators.md), [ADR-0014](0014-manifest-driven-ops-control-plane.md)
(settings, permissions), [ADR-0019](0019-country-packs.md) (the pack names the regime; dated note), [ADR-0021](0021-payment-providers.md) (rails, holders and accounts; dated note), decision-log D-495 to D-499 (tax research), D-500 to D-509
(Bangladesh legal research), D-510 to D-519 (engine, lock, books), D-520 to D-533 (billing), D-534 to D-544 (advance fee), BUG-0496 to BUG-0498, BUG-0507 to BUG-0513, BUG-0515, research
[`kb/legal/`](../legal/README.md), runbooks [`tax.md`](../runbooks/tax.md) and [`payments.md`](../runbooks/payments.md) §10, modules [`books.md`](../architecture/modules/books.md) §3.9,
[`sales.md`](../architecture/modules/sales.md) §3.2.1, [`billing.md`](../architecture/modules/billing.md) §3.5–§3.9, [`checkout.md`](../architecture/modules/checkout.md), [`ops.md`](../architecture/modules/ops.md).

**Revisit when:** an adviser verifies or corrects a rate (flip `verified_by_adviser`, record the reviewer in the research's Counsel status); a third country is added (reconsider R3 and the one-override-per-code limit); Bangladesh's
Finance Act 2027 (June 2027) changes rates or returns; a US or EU market needs sales-tax nexus or one-stop-shop logic (reconsider T4); the founders decide Owletly's own invoices may be issued by a different entity.
