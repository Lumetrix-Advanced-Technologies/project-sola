# Runbook — Tax per market (country-locked VAT / GST), rate changes, new countries and filing support

> Status: **Living** · Owner: Ops with the `books` and `billing` module teams · Created 2026-12-02 · Design: [ADR-0022](../adr/0022-tax-per-market-country-locked.md) (accepted 2026-12-02),
> [ADR-0019](../adr/0019-country-packs.md), [ADR-0021](../adr/0021-payment-providers.md) · Research: [`kb/legal/tax-per-market.md`](../legal/tax-per-market.md),
> [`tax-regimes.proposed.json`](../legal/tax-regimes.proposed.json), [`bangladesh-payments-and-bkash.md`](../legal/bangladesh-payments-and-bkash.md) · Modules: [`books.md`](../architecture/modules/books.md) §3.9,
> [`sales.md`](../architecture/modules/sales.md) §3.2.1, [`billing.md`](../architecture/modules/billing.md) §3.5–§3.9, [`ops.md`](../architecture/modules/ops.md) · Companion: [`payments.md`](payments.md) §10.
>
> **Not tax or legal advice.** Every rate, rule and classification in Owletly's tax configuration was researched by engineers and an AI assistant on 2026-12-02 and is **`verified_by_adviser: false`** until a named adviser has reviewed
> it and the review is recorded in the research's *Counsel status* table. This runbook is how to *operate* the configuration, not how to decide what is right. When in doubt, ask the adviser and write down the answer.

Contents: 1 The model in one page · 2 Who may change what · 3 Answering "which tax does this workspace use?" · 4 Change a country's rate · 5 Owletly's own invoices: issuer, code, price basis · 6 Workspaces in a country with no regime ·
7 Add a new country regime · 8 Filing-support exports and the monthly close · 9 VAT withheld at source, credit notes, certificates · 10 Go-live checklist and recording an adviser's review · 11 Troubleshooting · 12 Limitations ·
13 The Mushak-6.3 document (PDF)

---

## 1. The model in one page

| | Bangladesh (`BD`) | Australia (`AU`) | Every other country |
|---|---|---|---|
| Regime | `BD_VAT` (VAT and Supplementary Duty Act 2012 as amended) | `AU_GST` (GST Act 1999) | `UNCONFIGURED` |
| Merchant codes (sales, purchase) | `VAT15 VAT7_5 VAT5 VAT0 VATEX`, `VAT15P VAT7_5P VAT5P VATEXP` | `GST10 GST_FREE GST_EXPORT INPUT_TAXED`, `GST10P GST10_CAP GST_FREE_P` | none; merchants cannot create any |
| Registration statuses | `below_enlistment`, `enlisted_turnover_tax`, `registered_vat`, `registered_startup_exempt` | `not_registered`, `registered_gst` | — |
| Tax invoice | "Tax Invoice", Mushak-6.3 (credit note Mushak-6.7) | "Tax invoice" | plain "Invoice" + footer "No tax has been calculated…" |
| Rounding | half up, per line | half up, per document | n/a |
| Owletly's own subscription | issued by **Lumetrix** on the Bangladesh rail (bKash or Nagad; ADR-0028): `VAT15` by default | issued by **Lumetrix** on the Stripe rail: `GST10` in Australia, `GST_EXPORT` for a documented business abroad | the international rail's rules; the customer country's own VAT / GST is **never computed** |

**One dormant exception (2026-12-03, D-586; [ADR-0022 v0.4 note](../adr/0022-tax-per-market-country-locked.md)).** While an operator has switched `billing.bd_card_contingency` on, a Bangladeshi workspace may pay Owletly's subscription by card; its subscription then moves to Lumetrix's Stripe rail and its invoices are Lumetrix's, taxed under the Australian regime: `GST_EXPORT` **only** with the documented evidence (a declared business, its BIN, no Australian establishment, or an operator review with `billing.review_tax_profile`), otherwise the purchase is **held** (422 `tax_review_required`) and never taxed with `GST10`. Every such invoice's tax snapshot carries the warning that the treatment awaits counsel and an adviser. Procedure and the counsel gate: [`payments.md`](payments.md) §10.5; questions: legal Q14, Q20.

**The lock.** A workspace's regime is chosen by its country only (`platform.tenants.country`, through the country pack). It is never chosen by currency, billing rail or a merchant setting, and a workspace can use **only its own country's codes**: the API
refuses another's (422 `tax_country_locked`), the settings schema refuses editing another country's rate, and the database refuses to store a line that uses one (SQLSTATE `BK006`). A country with no regime is `UNCONFIGURED`: no tax is computed and
nothing is borrowed from Bangladesh or Australia.

**Where things live.** Built-in regime data is code (`internal/platform/taxpack/data_bd.go`, `data_au.go`, seeded from the research JSON). **Operator overrides** of a rate live in the books **global** setting `tax_rate_overrides`.
Which code Owletly's own invoices use, the issuers' registration numbers, price bases and the FX table live in the **billing** global settings. A merchant's registration status, BIN / ABN and address live on its books company.

## 2. Who may change what

| Change | Who | Where | Audited |
|---|---|---|---|
| A statutory rate, its effective date, source and review flag | platform operator with `ops.settings.write` | ops → **Tax** page (override editor), or ops → Modules → books → Settings → global layer `tax_rate_overrides` (`PATCH /ops/v1/modules/books/settings`, no `tenant_id`) | ops settings audit (before and after) |
| Regime *structure* (a code, a status, a rule, an invoice field, a new country) | engineers, by release | `taxpack/data_<cc>.go` + [`tax-regimes.proposed.json`](../legal/tax-regimes.proposed.json) + a books migration for code lists | pull request, ADR note |
| Which code Owletly's own subscription uses, price basis, issuer name / BIN / ABN / `tax_registered`, reporting currency | platform operator | ops → Modules → billing → Settings (global layer) | ops settings audit |
| FX rates for the revenue total | platform operator | actions `billing.set_fx_rate`, `billing.list_fx_rates` | audit with before / after |
| A workspace's legal name, BIN / ABN, registration status, address | the merchant (`books.settings.manage`) | console → Books → Taxes; `PATCH /v1/books/company` | books audit |
| A workspace's buyer details for Owletly's invoices (legal name, address, tax ID, business or consumer, withholding entity, Australian establishment) | the workspace owner | console → Plan & billing → **Tax details**; `PUT /v1/billing/tax-profile` | billing audit |
| Clear a consumer abroad for purchase; record a Mushak-6.6 certificate; record a refund | platform operator | actions `billing.review_tax_profile`, `billing.record_vds_certificate`, `billing.record_refund` | audit |

A **merchant can never edit a statutory rate or create a code of another regime**; a tenant-layer value of `tax_rate_overrides` is ignored.

## 3. Answering "which tax does this workspace use?"

* **The position:** `GET /v1/books/tax-regime` (merchant token) or the console's Books tax panel: `country`, `regime` (code, status, version, rates with `source_url`, `confidence`, `verified_by_adviser`), `registration_status`, `registration_id`,
  `charges_tax`, default sales and purchase code with rates in force today, `document_title`, `warnings`, the company's `codes` with their lock state (a code with a rate change dated later carries `scheduled_rate_bps` and `scheduled_from`) and `drift` (codes whose stored rate no longer equals the regime's rate in force today, §4).
* **Why a document has no tax / is titled "Invoice":** the merchant has not declared a registration status (legacy behaviour: the settings' default rates apply, plain title), a declared status charges no tax (`below_enlistment`, `enlisted_turnover_tax`,
  `not_registered`), the issuer is `tax_registered: false`, or the country is `UNCONFIGURED`.

| Error | Meaning | What to tell the merchant |
|---|---|---|
| 422 `tax_country_locked` | a code (or a product rate) of another country, or a rate outside the regime's sales rates in force | use the codes of your country (`GET /v1/books/tax-regime`); update the product's tax rate |
| 422 `tax_regime_unconfigured` | the country has no regime; no codes can be created | Owletly is not computing tax for your country; check your obligations with a local adviser (§6) |
| 422 `tax_rate_locked` | a code was created with a rate other than the regime's | omit the rate: it defaults to the regime's |
| 422 `tax_scope_mismatch` | a purchase code on a sale or the reverse | pick a sales code for sales |
| 422 `tax_not_registered` | the declared status charges no tax but a taxable code was used | declare your registration first, or use no tax code |
| 422 `tax_profile_required` / `tax_review_required` (billing) | the tax invoice needs the buyer's details / a consumer outside Australia is held | add Tax details; for a consumer, §9 |
| 422 `billing_country_locked` (billing) | an issuer would bill a customer of a country it may not bill (only possible after a country migration) | escalate to engineering |
| 503 `tax_unavailable` | the operator overrides are invalid | §4, fix the override |

## 4. Change a country's rate

Use this when a source says a statutory rate or its effective date changed (a Finance Act, an NBR order, an ATO notice, an adviser's letter). **Nothing here is a legal conclusion: an operator records what a cited source says.**

**Before you edit**

1. **Write the evidence down first** in [`kb/legal/tax-per-market.md`](../legal/tax-per-market.md): what changed, the source (URL or gazette reference, access date), the confidence (`high` = statute or official page read; `medium`; `low`) and, if an adviser confirmed it,
   their name and date in the research's *Counsel status* table ([`tax-per-market.md`](../legal/tax-per-market.md) §10). A permanent change also updates `tax-regimes.proposed.json` and the built-in data (engineers, next release): the override is the bridge until then.
2. **Owners are warned and moved automatically** (founders' P2-11, D-1096, 2026-12-07): the job `books.tax_rate_switch`
   turns the override into a row of the dated table `books.tax_rate_changes`, tells the owners of every workspace of that
   country `tax_rate_change_notice_days` (books global setting, 30) before `effective_from`, and **on the date** moves each
   workspace's books tax code from the old rate to the new one and every product at the old rate to the new one (stock's
   `contracts.ProductTaxRates`; prices unchanged), then tells the owners. Products move only when the old rate meant this
   code alone in the regime (otherwise the row says why in `products_skipped` and merchants choose). So **schedule the
   override at least 30 days ahead** when the statute allows.
3. **Watch it:** ops action `books.tax_rate_changes` lists the table (notice sent, applied, workspaces, codes and
   products moved); `{"run": true}` runs the switch now (idempotent). Removing the override before its date cancels the
   change (`cancelled_at`). Its `undated` list names overrides that change a rate **without** `effective_from` (stored
   before 2026-12-13; the hourly run also logs them): date them (step 4).
4. **Every rate change is dated** (since 2026-12-13, BUG-0555): a write that sets `rate_bps` of a taxable code without
   `effective_from` is refused (400 `validation_failed`, the field error names `effective_from`). For an **immediate
   correction** use today's date: the switch applies it on its next hourly run, or at once with
   `books.tax_rate_changes {"run": true}` (no advance notice is possible then). Without a date, billing, sales and new
   workspaces would move at once while the codes stored in merchants' books kept the old rate, and no tool moves those.
   The rule is checked only on the codes a write sets or changes (settings check `taxpack.rate_dated`, BUG-1022): an
   undated override stored before 2026-12-13 does **not** block other books settings writes (another code, a global
   key such as `tax_rate_change_notice_days`, or a workspace's books settings), but any edit of that code itself must
   add its `effective_from`.

**The edit.** The override holds, per country and code: `rate_bps` (basis points: 1600 = 16 %), `effective_from` (`YYYY-MM-DD`; required with the `rate_bps` of a taxable code, step 4), `source_url` **or** `source_ref` (required when `rate_bps` changes), `verified_at`, `confidence`, `verified_by_adviser`, `note`.
`PATCH` deep-merges objects and `null` removes a key, so one code can be edited without resending the rest:

```bash
curl -s -X PATCH "$API/ops/v1/modules/books/settings" -H "authorization: Bearer $OPS_TOKEN" -H 'content-type: application/json' -d '{
  "values": {"tax_rate_overrides": {"BD": {"VAT15": {
    "rate_bps": 1600, "effective_from": "2027-07-01",
    "source_url": "https://example.gov.bd/finance-act-2027.pdf", "verified_at": "2026-12-02", "confidence": "medium",
    "verified_by_adviser": false, "note": "Finance Act 2027 s.X per <who> on <date>; confirm with the adviser"}}}},
  "reason": "BD standard VAT rate per Finance Act 2027"}'
```

(Use the ops **Tax** page for the same edit with the schema's inline errors.) A write that breaks a rule answers **400 `validation_failed`** with field errors: `tax_country_locked` (the code belongs to another country: `AU.VAT15`),
`tax_regime_unconfigured` (a country with no regime), `out_of_range` (a 0 % code must stay 0, a taxable code needs a rate above 0, 0–10000), `source_required`, `invalid` (dates, URL, confidence), and an error on the code itself whose message names `effective_from` (a rate change without its date, step 4).

**What changes by itself**

| Area | Effect |
|---|---|
| `taxpack` regime (`Regime.At(date)`) | the new rate from `effective_from`, the built-in rate before it; the rate is marked `overridden` and `verified_by_adviser: false` unless you set it |
| Owletly's own invoices (billing) | invoices **issued on or after** `effective_from` use the new rate and snapshot the regime version; issued invoices and credit notes never change |
| `sales` | the default rate of a declared status follows the regime; products with an old explicit rate are refused from the effective date (step 2) |
| New workspaces | their seeded codes carry the regime's rate |
| ops Tax page, `GET /v1/books/tax-regime` | show the override, its source and the unreviewed flag |

**What does *not* change, and what to do**

* **Stored books tax codes move on the date** (2026-12-07, step 2): before the date `GET /v1/books/tax-regime` shows the
  code with `scheduled_rate_bps` / `scheduled_from` and a warning that it moves automatically on that date (not drift:
  the stored code matches the rate in force, BUG-1023). It lists them as `drift` from the date until the next hourly
  run, and for good only under an undated override stored before 2026-12-13 (`books.tax_rate_changes` → `undated`:
  give it a date, step 4). The merchant's drift warning says the codes move automatically and to contact support if it
  stays. Never edit `books.taxes` by hand (document and ledger guards, BK005 / BK006).
* **Stripe subscriptions** keep the tax rate they were created with: ask the merchant to re-subscribe (plan change) or update the subscription's tax rate in the Stripe dashboard.
* **One override per code.** A second change replaces the first, and before its `effective_from` the **built-in** rate applies, not the first override's rate. If documents may be backdated into the first window, have engineering move the first rate into
  the built-in data (a release) before you replace the override.
* **Reverting:** `PATCH` the code to `null` (removes the override) or set the correct values with a source. Revert is itself an audited settings write.

Settings reads are cached for a few seconds and converge across server processes within that time, so verify after a short wait.

**Verify.** (1) `GET /v1/books/tax-regime` with a Bangladeshi test workspace: before `effective_from` the code shows `scheduled_rate_bps` (the new rate) and `scheduled_from`, and the regime's `rate_bps` is still the rate in force; from the date the regime's `rate_bps` is the new rate. (2) Billing health (`GET /ops/v1/modules`, details `tax_setup_warnings`) does not show a settings error and,
for a rate edit, a test subscription in a simulator-mode workspace issues an invoice at the expected rate and date. (3) Add the change to [`changelog.md`](../changelog.md) and the research change history.

## 5. Owletly's own invoices: issuer, code, price basis

All in the **billing** global settings (ops → Modules → billing → Settings). The issuer's regime is its country's; billing only chooses *which of that regime's codes* applies.

| Setting | Meaning | Default |
|---|---|---|
| `issuer` (`legal_name`, `abn`, `address_lines`, `email`) | the one legal seller and invoice issuer on every rail: Lumetrix (D-1675, [ADR-0028](../adr/0028-lumetrix-sole-owner.md)); its ABN is printed as an additional seller field (`abn`) on both rails once set — the registration under the regime's label stays the rail profile's `registration_id` (the BIN on the Bangladesh rail; on the international rail the ABN is that registration) — and its legal name, address and email on the tax snapshot's seller line | `legal_name: "Lumetrix"`, everything else empty (operators enter the legal values in ops) |
| `bd_collection_agent` (`legal_name`, `bin`, `address`) | optional: a Bangladesh-registered collection agent holding a wallet merchant account on Lumetrix's behalf; one extra legal line on Bangladesh invoices, never a holder (CF-01 open) | empty |
| `issuer_bd` (`name`, `address`, `country` = `BD` only, `registration_id` = the **BIN** (the Mushak-6.3 seller registration; the ABN never replaces it), `tax_registered`, `timezone`, `fiscal_year_start_month` = 7) | the Bangladesh rail's invoice profile (regime BD VAT, filing zone, fiscal year); issued by Lumetrix; settled by the bKash and Nagad accounts | `tax_registered: true`, empty BIN (a warning until a registration is set), empty `address` (the seller's address is `issuer.address_lines`; §10 gate 2) |
| `issuer_intl` (same keys, `country` = `AU`, `registration_id` = Lumetrix's **ABN**) | the international rail's invoice profile (AU GST); issued by Lumetrix; settled by the Stripe account | `tax_registered: true`, empty ABN |
| `tax.rules.BD.domestic_code` | `VAT15` \| `VAT5` \| `VATEX` (C-BD-6): the rate on a Bangladeshi subscription | `VAT15` (cannot under-collect; `VAT5` = ITES, `VATEX` = registered startup are adviser decisions: [`tax-per-market.md`](../legal/tax-per-market.md) §3.3) |
| `tax.rules.AU.domestic_code`, `foreign_code`, `foreign_fallback_code` | Lumetrix to Australia / to a documented business abroad / when the evidence is missing | `GST10`, `GST_EXPORT`, `GST10` |
| `tax.price_basis` per currency (`inclusive` \| `exclusive`) | whether the catalog price already contains the tax | BDT and AUD inclusive, USD exclusive; changes affect invoices issued afterwards only |
| each rule's `verified_by_adviser` and `note` | the adviser's name and date when set | `false` |
| `reporting.currency`, the FX table | the revenue total's currency (default USD); `billing.set_fx_rate {from_currency, to_currency, rate, as_of, source, note?}` | none: enter month-end rates before reporting |

* **An entity that is not registered** (BIN or ABN not yet issued, or below the threshold): set `issuer_*.tax_registered` to `false`. Its invoices then carry **no tax** and are titled "Invoice"; an unregistered business must not charge VAT / GST or issue a
  Mushak-6.3 (tax-per-market §4.1). Turn it back on in the same change as entering the registration number. Customers that are limited companies may refuse to pay an unregistered supplier (s.49(2)): tell sales.
* Putting `GST10` under `tax.rules.BD`, or any other country's code, is refused at write time (400); a broken catalog answers 503 `billing_settings_invalid` and degrades health instead of charging a wrong price.
* **Existing invoices never change.** A change of code, basis or issuer text affects invoices issued after it. A BD invoice number is `OWL-BD-<fiscal year start>-<seq>` (July–June); AU / international numbers restart each calendar year.

## 6. Workspaces in a country with no regime

For any country other than `BD` and `AU` the workspace is `UNCONFIGURED` (this is a **product-safety default, not a legal conclusion that no tax is due**):

* tax codes cannot be created; sales and billing documents carry no tax; documents are titled "Invoice" with the footer "No tax has been calculated on this document. Tax rules for {country} are not configured in Owletly.";
  the console shows "Tax is not configured for {country}. Owletly is not calculating VAT, GST or sales tax on your sales or invoices. Check your obligations with a local tax adviser."
* **Owletly's own invoices to such a customer** (Lumetrix, Stripe rail) follow the AU rules (usually `GST_EXPORT`); the customer country's VAT / GST is not computed. A **business** abroad must give its tax ID at purchase; a **consumer** abroad is held
  (422 `tax_review_required`) until an operator runs `billing.review_tax_profile {note}` for the tenant after checking with the adviser (foreign suppliers of digital services to consumers often must register locally). `clear: true` removes the review.
* **How to find them:** ops → Tenants shows each workspace's country; compare with the Tax page's list of regimes. There is **no dedicated ops list or alert** yet (the alert is a log line, [`books.md`](../architecture/modules/books.md) §12).
* **What to do when a market opens:** research it ([`kb/legal/`](../legal/README.md) §Conventions), pick an adviser, then §7. Until then tell the merchant plainly that Owletly is not calculating tax for their country.

## 7. Add a new country regime

Adding a country is an **engineering change with an ADR note and an adviser**, never a settings edit (operators cannot add regimes through settings; the override schema lists only configured countries). Checklist, in order:

1. **Research and adviser.** A section in [`tax-per-market.md`](../legal/tax-per-market.md) (or its own file in `kb/legal/`): law, rates, registration thresholds, invoice particulars, rounding, return periodicity, sources with URL and access date, confidence per item,
   questions for an adviser in that country, and an entry in `tax-regimes.proposed.json`. Every value starts at `verified_by_adviser: false`. Record the adviser and scope in *Counsel status* when they review.
2. **Decision records.** A dated amendment note on [ADR-0022](../adr/0022-tax-per-market-country-locked.md) (a *new ADR* if the design, not just the data, changes) and, when the country also needs payment rails or providers, an [ADR-0019](../adr/0019-country-packs.md) /
   [ADR-0021](../adr/0021-payment-providers.md) note and a country-pack literal. A decision-log row and a changelog line.
3. **Regime data.** `services/core/internal/platform/taxpack/data_<cc>.go` with a `regime<CC>()` function (rates with provenance, registration statuses with default codes, rounding, invoice rules, account names, warnings) registered in `builtinRegimes()`; bump `taxpack.Version`.
   Rate codes must match `^[A-Z][A-Z0-9_]{1,19}$` and be **disjoint from every other regime's codes**. `CodeFor(cc)` and `countrypack.Pack.TaxRegime` then resolve automatically.
4. **Database lock.** A forward-only books migration (pattern: `0005_tax_country_lock.sql`) that extends the CHECK `taxes_regime_code_country` and the backfill lists with the new codes and country. `TestMigrationCodeListsMatchTaxpack` fails until the migration's lists equal `taxpack`.
5. **Tests.** Extend `taxpack` tests (`TestForCountryLock`'s country list, `TestCheckCode`, `TestComputeTable`, `TestRoundingModes`, `TestParityWithResearchJSON`), the books lock and seeding tests, sales pricing, and the billing decision tests if Owletly issues invoices from an entity in that country
   (billing's `tax.rules` and the issuer schema are written for `BD` and `AU` today; a new *customer* country needs no billing change, a new *issuer* country does).
6. **Frontends.** `apps/ops/src/lib/taxRegimes.ts` (`COUNTRY_NAME`), the console tax panels if they name countries, SDK types if fields change; `npm run typecheck && npm test`.
7. **KB.** [`books.md`](../architecture/modules/books.md) §3.9, [`sales.md`](../architecture/modules/sales.md) §3.2.1, [`billing.md`](../architecture/modules/billing.md) §3.5 as needed, [`data-model.md`](../architecture/data-model.md) if a table changes, this runbook, the changelog.
8. **Rollout.** Existing workspaces of that country change from `UNCONFIGURED` to the new regime on deploy: they have **no declared registration status** (legacy behaviour: plain "Invoice") and **no tax codes** until `books.provision_chart_of_accounts` adds the regime's codes to existing
   companies (run it for the affected tenants; idempotent). Announce it: merchants must declare their status (console → Books → Taxes) before their documents become tax invoices.

## 8. Filing-support exports and the monthly close

**Owletly does not file anything.** The adviser files (Bangladesh: Mushak-9.1 monthly, due within 15 days of the month's end, monthly returns restored 14 Oct 2026 and **medium** confidence; Australia: BAS). These views give the adviser the numbers.

**Owletly's own VAT / GST** (platform administrators, permission `ops.billing.read`, read-only operators included):

```bash
# month in UTC dates; `to` is exclusive; add &country=BD|AU to narrow (&holder=lumetrix is the only holder since ADR-0028; patihash → 400)
curl -s -H "authorization: Bearer $OPS_TOKEN" "$API/ops/v1/billing/tax-summary?from=2026-12-01&to=2027-01-01&format=csv" -o tax-summary-2026-12.csv
curl -s -H "authorization: Bearer $OPS_TOKEN" "$API/ops/v1/billing/revenue?from=2026-12-01&to=2027-01-01&reporting_currency=USD&format=csv" -o revenue-2026-12.csv
```

Both are also buttons in the ops console (**Tax** and **Revenue** pages, Export CSV).

* **Tax summary columns:** `holder, holder_entity, country, regime, tax_name, code, rate_bps, currency, period, invoices, taxable, tax, tax_paid, vat_withheld, certificates_pending, credit_notes, credit_note_tax, voids, voided_taxable, voided_tax, net_tax, verified_by_adviser`.
  One row per regime (holder always `lumetrix` since ADR-0028; bKash and Nagad together under BD VAT, never split by account) × code × currency × month. Regimes are **never netted**.
  `net_tax = tax − credit_note_tax − voided_tax`. An invoice voided in a later month stays in its issue month's `invoices` / `tax` (a filed month never changes) and is
  reversed in the month of the void (`voids`, `voided_tax`: a decreasing adjustment, like a credit note); one voided in its own month appears in neither (BUG-0990,
  2026-12-18; the revenue report's rule, P2-08 / D-1442). Columns `voids … voided_tax` were inserted before `net_tax` that day.
* **Revenue columns:** `row_type` (detail, account, holder, currency, converted total, reconciliation), `holder, holder_entity, holder_country, account, account_label, currency, plan, month, invoices, invoiced, invoiced_net, invoiced_tax, paid_invoices,
  collected, vat_withheld, tax_collected, refunds, refunded, refunded_tax, outstanding, net_revenue, fx_rate, fx_as_of, fx_source, note`. **Net revenue excludes VAT / GST** (output tax is the issuer's liability); `collected + vat_withheld` equals the paid invoice totals.

**Monthly close checklist (operator)**

1. Enter **month-end FX rates** (`billing.set_fx_rate`) for BDT, AUD and USD with a citable source (Bangladesh Bank reference rate, RBA, a bank statement). The revenue report's `complete: false` and `missing_currencies` name any gap.
2. Run the revenue and tax summary for the month. **`reconciliation.balanced` must be true** (CSV: the `reconciliation` row). `false` is a defect: report it to the billing team, never adjust figures by hand.
3. Chase **certificates pending** (Mushak-6.6) for the Bangladesh-rail lines (§9): the adjustment needs the certificate within 6 tax periods (s.50).
4. Check the `credit_notes` columns against refunds actually made in the bKash, Nagad and Stripe panels (refunds are recorded, not executed, §9).
5. Hand the CSVs and the `verified_by_adviser` column to the adviser. Anything `false` is an *unreviewed* figure: say so.
6. Keep the files: Bangladeshi financial records are kept **12 years** in the conservative default (research R16); billing never deletes invoices or credit notes.
7. Keep the **bank-transfer record** for money swept from the bKash and Nagad collection balances to the owner's bank account (the ITES income-tax exemption is reported to need income received through bank transfer: research R23, counsel Q12).

**A merchant's own VAT / GST** is the merchant's to file. Owletly gives the merchant `GET /v1/books/reports/vat-summary`, its tax documents and the books reports. Mushak-9.1 and BAS exports, the Tk 30 lakh / 50 lakh and A$75,000 threshold monitor and the Mushak-6.3 PDF are **not built** (§12).

## 9. VAT withheld at source, credit notes, certificates

* **The declaration needs the BIN and an operator's review** (founders' P2-07 option 1, D-1053, 2026-12-07): declaring
  without a BIN (9-13 digits) is refused (`bin_required`); until an operator approves it, invoices carry the full VAT
  (with a warning on the invoice and a note in Tax details). Work the queue: ops action `billing.withholding_queue`
  (declarations to review, missing certificates with due dates, late first, and the chaser); check the BIN on the NBR's
  register and that the customer is a limited company or has turnover of Tk 10 crore or more, then
  `billing.review_withholding {approve, note}` for that workspace. Changing the declaration or the BIN clears the review.
* **Certificate deadline:** the Mushak-6.6 certificate is due `withholding.certificate_days` (30) after the invoice was
  paid; owners are reminded `reminder_days_before` (7) days before and told once when it is late (job
  `billing.vds_certificate_alerts`), and the **named chaser** (billing settings `withholding.chaser_name` /
  `chaser_email`; founders to name the person) gets a daily email listing every late certificate.
* **A customer that is a withholding entity** (any limited company, or turnover of Tk 10 crore or more; the workspace declares it in Tax details and an operator approved it) is invoiced in full but pays `amount_due = total − VAT`. The invoice becomes **paid** when that net amount arrives; the VAT part is
  `vds_status: pending` and is **never dunned** or counted as unpaid. Record the **Mushak-6.6** certificate when the customer sends it: the owner (`POST /v1/billing/invoices/{id}/vds-certificate`) or an operator
  (`billing.record_vds_certificate {invoice_id, certificate_number, certificate_date}`) → `received`. The tax summary's `certificates_pending` counts the rest per month.
* **Refunds are recorded after the fact:** refund the customer in the provider's merchant panel (bKash, Nagad) or the Stripe dashboard or by bank transfer, then `billing.record_refund {invoice_id, amount_minor, reference, reason, off_platform?}` (dangerous: `confirm: true`).
  It issues a numbered **credit note** (`OWL-BD-CN-…`, `OWL-INT-CN-…`) with the original invoice's number and date, the nature, the tax effect pro rata (the last refund takes the remainder) and, for Bangladesh, a flag when the VAT effect exceeds Tk 5,000 (recipient BIN needed, s.52).
  Its seller line (`tax.issuer`) is the same as an invoice's — Lumetrix on every rail, the regime's registration (BIN / ABN) plus the ABN once setting `issuer.abn` is recorded (ADR-0028); the regime country is the invoice's — and a Bangladesh credit note carries the collection agent's line only when `bd_collection_agent` is set. Credit notes recorded before 2026-12-22 have no seller line.
  bKash refunds are refused after 60 days or beyond 10 partial refunds unless `off_platform: true`; **an invoice paid net of VAT withheld cannot be refunded here** (`vds_refund_manual`): handle it with the adviser.
* **A consumer outside Australia** tries to buy a plan: 422 `tax_review_required`. Check with the adviser, then `billing.review_tax_profile {note}` for that tenant (audited). A **business** abroad without a tax ID: 422 `tax_profile_required`, the owner adds it in Tax details.

## 10. Go-live checklist and recording an adviser's review

Tax is **configured and computed in dev and in simulator mode already**; what is gated is issuing tax invoices to real customers, telling them about tax and filing. The gate is a **conscious decision**, not a code block (blocking invoices on a flag would suspend billing for everyone).
Tick every line, per rail, and write the outcome in the logbook (`kb/logbook`, a short entry with date and names):

| # | Item | Owner | Done when |
|---|---|---|---|
| 1 | The ADR-0021 live gates for the rail (counsel items, a recorded sandbox run, the four switches) | founders, ops | [`payments.md`](payments.md) §5 and §9 |
| 2 | Lumetrix registered for VAT / GST: its **ABN and GST registration** (setting `issuer.abn`; printed on both rails), its **registered address and billing email** (`issuer.address_lines`, `issuer.email`: the seller's address on every invoice — the Bangladesh profile ships without an address, so until these are recorded a Bangladesh invoice prints no seller address) and, for the Bangladesh rail, the BIN of whoever the Bangladeshi authority treats as the supplier (Lumetrix or a collection agent, CF-01: `issuer_bd.registration_id` or `bd_collection_agent.bin`) | founders | `issuer.abn`, `issuer.address_lines` and `issuer.email` set; `issuer_bd.registration_id` or `bd_collection_agent` recorded as counsel decides; `tax_registered` true, or false with a conscious decision to issue plain invoices |
| 3 | The rate code for Owletly's subscription confirmed by a **Bangladeshi VAT adviser** (15 % standard, 5 % ITES or exempt as a registered startup) and whether VDS applies | founders, adviser | `tax.rules.BD.domestic_code` set; the adviser's name and date in `note`; `verified_by_adviser: true` |
| 4 | Lumetrix's treatment of customers outside Australia (export evidence, Australian establishment, consumers) confirmed by an **Australian registered tax agent** | founders, adviser | `tax.rules.AU.*` set, `verified_by_adviser: true`; consumer policy decided |
| 5 | Mushak-6.3 may be issued electronically from billing; invoice particulars confirmed | adviser | recorded in Counsel status |
| 6 | The Counsel status table of the research is filled in (who, when, scope, outcome) | research owner | [`tax-per-market.md`](../legal/tax-per-market.md) §10 and [`bangladesh-payments-and-bkash.md`](../legal/bangladesh-payments-and-bkash.md) §11 |
| 7 | `GET /ops/v1/modules` → billing details: no `tax_setup_warnings` about missing registration ids or unverified rules (or each accepted in writing) | ops | warnings empty or listed in the logbook entry |
| 8 | One real invoice per rail checked end to end by the adviser: title, serial, BIN / ABN, rate, amounts, buyer details | adviser | signed off in the logbook |

**Recording an adviser's review.** (1) Put the reviewer, date, scope and outcome in the research's *Counsel status* table. (2) Set `verified_by_adviser: true`, `verified_at` and a `note` naming the reviewer on the affected override (books `tax_rate_overrides`) or billing rule.
(3) If the adviser *corrected* a value, change the value with its new source (§4) and keep the old one in the research change history. (4) Engineers copy confirmed values into the built-in data and the research JSON in the next release. The review is per value: never flip a whole
regime to reviewed on a partial review.

## 11. Troubleshooting

| Symptom | Likely cause | Check or fix |
|---|---|---|
| Merchant says the console shows another country's tax names or codes | the workspace country is wrong, or the company predates the lock | `GET /v1/books/tax-regime`: `country` must equal the workspace's; migration 0005 aligned companies, a later country change is not guarded (§12) |
| `drift` is not empty | a dated change whose date came and the hourly switch has not run yet, or an undated override stored before 2026-12-13 | `books.tax_rate_changes`: `{"run": true}`; if it lists the code under `undated`, date the override (§4 step 4); do not edit by hand |
| An order fails 422 `tax_country_locked` on a catalog line | the product's explicit rate is not one of the regime's sales rates in force (a rate change, or a wrong rate typed) | merchant edits the product's tax rate (or clears it to follow the status default) |
| An Australian merchant's storefront says "Prices include VAT" | the workspace's country is wrong (the page prints the API's `totals.tax_label` since 2026-12-13, BUG-0549) | `GET /v1/books/tax-regime`: `country` must be `AU` (§12); [`checkout.md`](../architecture/modules/checkout.md) §11 |
| A Bangladeshi invoice has no tax | the merchant's declared status charges none, no status is declared and the settings' default is 0 (a VAT-exempt SME), or it is a legacy invoice | `GET /v1/books/tax-regime`; for Owletly's own: `tax_status` on the invoice (`legacy`, `not_registered`, `unconfigured`, `computed`, `provider`) |
| An Owletly invoice shows "tax_status: not_registered" | `issuer_*.tax_registered` is false | §5 |
| A Stripe invoice warns "provider charged …" | the subscription carries an old tax rate (rate or price-basis change) | update the subscription's tax rate in Stripe or re-subscribe |
| 400 `validation_failed` saving `tax_rate_overrides` | the lock or a rule was broken | the field errors list the code and rule (§4) |
| 503 `tax_unavailable` on checkout or renewal | the stored overrides are invalid | fix them; no invoice is issued without tax data |
| Revenue total says `complete: false` | no FX rate on or before the end date for a currency | `billing.set_fx_rate` for it, reload |
| `reconciliation.balanced` is false | a defect | report to billing; keep the CSV; never adjust |
| A merchant paid net of VAT and the invoice stayed open | the workspace had not declared itself a withholding entity, so the net is a short payment | the owner declares it in Tax details, or an operator reconciles with `billing.mark_invoice_paid` and a reference; then record the certificate |

## 12. Limitations

* **Nothing here is adviser-verified.** The configuration is *proposed*; the live gate is §10.
* **Only `BD` and `AU` have regimes.** Every other country is `UNCONFIGURED`; there is no sales-tax, EU VAT or GST-for-India logic and no reverse-charge text. The customer country's own tax on Owletly's invoices is not computed.
* **Rate changes:** billing, sales and new workspaces follow an override at once; stored books codes and products move on its `effective_from` (`books.tax_rate_switch`, §4; a date is required since 2026-12-13); **existing Stripe subscriptions do not**. One override per code. Removing an override **after** it was applied, or setting the built-in rate back, is not switched: stored codes keep the applied rate (engineering).
* **Changing a workspace's country** after taxed documents exist is not a guarded action (research C-LOCK-5): the company keeps its old country, its lines then refuse the old codes, and engineering must migrate it.
* **Not built:** the Tk 30 lakh / 50 lakh and A$75,000 threshold monitor, Mushak-9.1 and BAS exports, the turnover-tax invoice (Mushak-6.9), non-creditable GST (`INPUT_TAXED_P`), a list of workspaces in unconfigured countries, executing refunds on the provider, mirroring Stripe refunds, switching
  stored codes back when an applied override is removed. The Mushak-6.3 PDF exists since 2026-12-23 (§13); electronic Mushak-6.3 through NBR-approved software and the Mushak-6.7 credit note of Owletly's own invoices do not.
* **Rounding** is implemented in `taxpack` (half up on the tax amount) and in books' own line computation (D-518); they agree on all tested cases.
* Dates in this runbook are 2026-12-02 research. Re-check Bangladeshi rules after each June Finance Act and at least every six months ([`kb/legal/README.md`](../legal/README.md)).

## 13. The Mushak-6.3 document (PDF)

Since 2026-12-23 (beta track E13) every **Bangladesh invoice** — Owletly's own on the bKash / Nagad rail (`billing`) and a
merchant's customer documents behind the Bangladesh pack (`books`) — can be produced as a PDF laid out to the NBR's
**form Mushak-6.3** (VAT and SD Rules 2016, rule 40(1)(c) and (f)): the government header, the registered person's
name, BIN and address of issue, the buyer's name, BIN and address, the serial number with the date and time of issue,
the table (description and service code, unit, quantity, unit price excluding VAT, value, SD rate and amount, VAT rate
and amount, value including all duties and taxes), the totals, VAT deducted at source and the amount payable, the
footer notes and the signature line of the responsible person. Labels are **Bangla or English** (`?lang=bn|en`);
amounts keep Western digits either way. The renderer is pure Go (`services/core/internal/platform/pdf`): Bengali is
shaped with `github.com/go-text/typesetting` (a HarfBuzz port) into the embedded, subset **Noto Sans** and **Noto Sans
Bengali** fonts (SIL Open Font License 1.1, which permits embedding in documents; `platform/pdf/fonts/README.md`). No
browser is involved. An unregistered issuer's document is a plain "Invoice" without the form reference (§5).

**What the document prints is the invoice's own tax snapshot.** The rate, the code, the price basis, VDS and whether an
adviser verified the rule (`verified_by_adviser`) are taken from the invoice as issued and never recomputed; the footer
says "Rate and treatment confirmed by a tax adviser." or "… not yet confirmed …" accordingly (D-1678: the flags flip
through the acceptance route, §10, and documents issued afterwards print the new value). The **service code** column
carries `S099.10` (ITES) on a `VAT5` line — the code the VAT5 decision rests on (D-1049) — and is left blank for every
other code until the adviser names one; books lines carry none (an open item for the adviser's review).

Owletly's own invoices (billing):

* **When:** job `billing.document` is queued in the transaction that issues the invoice and renders both languages into
  `billing.invoice_documents` (bytea, 2 MiB cap per file; a document is tens of kilobytes). A link used before the job
  ran renders on the spot, so the e-mail never waits for the job.
* **E-mailed:** the `billing.invoice.issued` event carries `document_url` and `document_urls`, and notify prints both
  links (English and Bangla) in the `billing_invoice_issued` e-mail the owners receive for every open invoice; there is
  no second notice. The unit column speaks the document's language (সেবা, একক, প্যাক in Bangla).
* **Where:** `GET /v1/billing/invoices/{id}` carries `document_url` (English) and `document_urls` (`bn`, `en`): signed
  public links `GET /public/v1/billing/document/{token}?lang=…` (the pay-link token scheme, `OWLETLY_LINK_SECRET`, seven
  years from issue, rate limited per IP, 404 for anything forged or expired). Signed-in readers (owner, admin,
  accountant) also have `GET /v1/billing/invoices/{id}/document?lang=…`. The console's invoice page has **Download PDF**
  and **বাংলা PDF**.
* **Not yet:** the PDF travels as its signed links, not as a MIME attachment (the mail transport sends text and HTML
  only; a stored copy is a tax record of one workspace, and the link is MAC-checked, kind-bound and rate limited). A
  credit note (Mushak-6.7) has no PDF.

A merchant's documents (books, Bangladesh pack): `GET /v1/books/invoices/{id}/print?lang=bn|en` (`books.read`) renders
a posted customer invoice or credit note from its `tax_document` block (the company's legal name, address and BIN as
recorded on the company, the buyer's BIN as entered on the document, the lines' own rates) inline for the browser's
print dialogue. A draft has no number and answers 409; a document of another regime answers 422 `print_not_available`
(the NBR form is not an Australian tax invoice). Two gaps are the books domain's, not the renderer's: a books document
records the buyer's name and BIN but no address, so the form's "Buyer's address" line prints "—" (a B2B Mushak-6.3 wants
it; books needs a buyer address on `tax_document.buyer`), and books lines carry no service code (the adviser item
above).

**Checking a document:** `pdftotext file.pdf -` reads it back in logical order (every text run carries its text as
`ActualText`); the layout is frozen by golden files in `platform/pdf/mushak/testdata` (`go test -update` after a
reviewed layout change; `OWLETLY_PDF_DUMP=<dir>` writes the PDFs to look at with `pdftoppm`).
