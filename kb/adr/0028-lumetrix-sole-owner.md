---
status: "accepted"
date: 2026-12-22
accepted: 2026-12-22
decision-makers: ["Founder (Lumetrix)", "Billing lead", "Platform architect"]
consulted: ["Ops lead", "Payments lead", "Security reviewer", "Counsel (open items in More Information)"]
informed: ["All engineers", "Product", "Finance", "Support"]
supersedes: []
superseded-by: ""
tags: [billing, revenue, tax, invoices, ownership, lumetrix, bkash, nagad, stripe, country-packs, contingency, migration]
---

# ADR-0028: Lumetrix is Owletly's sole owner, seller of record and invoice issuer; settlement accounts hang off one holder

> **Accepted 2026-12-22** on the founder's instruction of the same day (decision log **D-1675**). Companion decision
> **D-1676** (every platform credential lives in the server `.env`) is recorded in [security.md](../architecture/security.md)
> and is out of this record's scope except where it touches the wallet merchant accounts (§Consequences, tax).

## Context and Problem Statement

Since the founders' decisions of 2026-12-02 (D-545 to D-548) Owletly's own subscription money has been modelled with
**two holder entities**: `patihash` (a Bangladesh-registered company holding the bKash and Nagad merchant accounts and
issuing the Bangladesh rail's Mushak-6.3 invoices) and `lumetrix` (an Australian company holding the Stripe account and
issuing the international rail's invoices). [ADR-0021](0021-payment-providers.md) built the two rails,
[ADR-0022](0022-tax-per-market-country-locked.md) locked each rail's tax regime to its issuer's country, and billing's
revenue report, tax summary, month closing, token accounts and the card contingency (D-585 / D-586) all carry a
**holder dimension**: rows per account × holder, a holder × currency level, MRR per holder, periods counted in *each
holder's* time zone, a "management view" label on every converted total because the holders were different legal
entities, and an internal `issuer_*.entity` field ("patiHash") kept out of every merchant-facing response (B-01).

On 2026-12-22 the founder decided (D-1675): **Lumetrix is Owletly's sole owner, the seller of record and the invoice
issuer in every market.** patiHash is no longer a holder, a seller or an issuer. The wallet constraint is a fact of the
providers, not a choice: Stripe does not onboard Bangladesh businesses, and bKash and Nagad open merchant accounts only to a
Bangladesh-registered entity. If such an entity is ever needed to hold a wallet merchant account, it acts as a **licensed
collection agent** on Lumetrix's behalf and never appears as a holder, issuer or name in the product.

**How does billing record one owner without losing the settlement-account view the operators reconcile, the per-rail tax
filing (BD VAT, AU GST), the gapless invoice sequences, and the data already stored under the old holder?**

Standing decisions respected: D-587 (Owletly never holds buyer money), D-746 (no platform data for AI training), D-1120
(Nagad only for Owletly's own subscriptions), D-1081 (the name is "Owletly"), D-1035 (Lumetrix owns the software),
ADR-0021 / 0025 / 0026 / 0027.

## Decision Drivers

* D-1675: one owner, one seller of record, one issuer; patiHash out of the model and out of the product.
* Keep what operators reconcile: revenue **per settlement account** (bKash, Nagad, Stripe), the reconciliation block and
  the closed-month snapshots must keep working and adding up.
* Keep tax **per rail**: Bangladesh invoices are BD VAT documents (Mushak-6.3, periods in Asia/Dhaka), international
  invoices follow AU GST; the regime follows the rail, never the holder count (ADR-0022, kb/legal/tax-per-market.md).
* Issued invoice numbers never change (D-736): `OWL-BD` and `OWL-INT` sequences stay.
* Forward-only, auditable data migration (convention: applied migrations are never edited; counts logged).
* No real legal data in code: legal name, ABN, addresses and a possible agent's BIN are settings, test values only in tests.
* Nothing merchant-facing changes: the public issuer line stays "Lumetrix · Owletly team" (B-01, NEW-4).

## Considered Options

1. **Keep two holders** and only rename the labels.
2. **One holder "lumetrix" with settlement accounts** (bkash | nagad | stripe, plus sslcommerz when it collects Owletly's
   own invoices) and an **optional collection-agent record** shown only on the Bangladesh invoice's legal line.
3. **One holder plus a modelled agent entity** (a second entity row with its own revenue rows, intercompany receivable and
   tax split).

## Decision Outcome

Chosen option: **2 — one holder `lumetrix` with settlement accounts and an optional collection agent record**, because it
follows D-1675 literally (one owner, one issuer), removes half of the revenue report's complexity (the holder dimension
collapses to one row per currency) while keeping the account view and the reconciliation intact, keeps the per-rail tax
regimes of ADR-0022 untouched, and gives the Bangladesh invoice the one legal line a wallet merchant account may one day
require without making the agent a party to revenue.

### The model

| Concept | Before (D-545 to D-548) | Now (D-1675) |
|---|---|---|
| Holder entities (`contracts.Holder*`) | `patihash`, `lumetrix` | **`lumetrix` only** (`HolderPatiHash` removed) |
| Settlement accounts (`contracts.Account*`) | bkash, nagad → patihash; stripe → lumetrix | bkash, nagad, stripe → **lumetrix** (`AccountsOf("lumetrix")` = all three; `sslcommerz` is added the day it collects Owletly's own invoices) |
| Rails | `bkash` (BD, issuer patiHash), `stripe` (INTL, issuer Lumetrix) | unchanged ids; **both issued by Lumetrix**; a rail is now a tax-and-numbering profile, not an entity |
| Public issuer line | "Lumetrix · Owletly team" | unchanged |
| Internal entity (`issuer_*.entity`) | "patiHash" / "Lumetrix", kept out of merchant responses | **derived** from the new setting `issuer.legal_name`; the field stays only for stored invoice snapshots and old layers (deprecated) |
| New settings | — | `issuer` {legal_name, abn, address_lines[], email} (global; the one legal seller) and `bd_collection_agent` {legal_name, bin, address} (optional) |
| Collection agent | not modelled; CF-01 ambiguity | a **record**, never an entity: printed as one extra legal line on Bangladesh invoices when set; absent from revenue, tax summary, MRR and every merchant API |

### Consequences

**Revenue report** (`contracts.Billing.Revenue`, ops `GET /ops/v1/billing/revenue`, CSV). `by_account` stays exactly as it
is (account × currency; an invoice's account is the provider that collected it). `by_holder` **collapses to one row per
currency** (holder `lumetrix`, `holder_entity` = `issuer.legal_name`, `holder_country` AU) and therefore equals
`by_currency` figure for figure; MRR becomes one row per currency. The reconciliation block is unchanged in shape and
still checks detail → account → holder → currency and converted account → holder → total. **Month rows keep their rail's
time zone** (`issuer_bd.timezone` Asia/Dhaka for Bangladesh invoices, `issuer_intl.timezone` for the rest): the zone is a
property of the rail's filing calendar, not of the entity, so a calendar-date period is still each rail's own days
(BUG-0548) and a closed month still freezes each rail's own month. The converted total keeps its "management view" label,
now because currencies are mixed at operator-approved rates, no longer because of different legal entities. The token
figures (ADR-0027 §9) follow the bucket's **account's rail** for their period bounds; a promotional bucket follows its
workspace's rail.

**Tax.** BD VAT stays on the Bangladesh rail and AU GST on the international rail (ADR-0022's country lock is untouched;
`issuer_bd.country` is still BD because it names the *regime* of that rail's invoices). The Mushak-6.3 seller is
**Lumetrix's legal name with its ABN** (setting `issuer`): the tax snapshot's `issuer` party keeps the public `name`
"Lumetrix · Owletly team" (B-01: what the merchant reads) and carries `legal_name`, the registered address (`address_lines`
joined; the rail profile's address until recorded — the Bangladesh profile ships without one, since a Dhaka placeholder
under an Australian seller would be wrong, so a Bangladesh invoice prints no seller address until the operators record
`issuer.address_lines`, runbooks/tax.md §10 gate 2), the billing `email` and, once set, the ABN as its own seller field `abn`
on both rails. The console's invoice document prints them under the public line (the legal name when it differs from it,
the address, the regime's registration, the ABN, the email). The registration `id_label` / `id` stays the **regime's**: the profile's `registration_id` under the regime's
label — on the Bangladesh rail the BIN (`issuer_bd.registration_id`), the one id a Mushak-6.3 requires (taxpack
`RequiredFields`), which the ABN never replaces and whose missing-BIN warning the ABN never silences; on the international
rail the regime's label is ABN, so the setting's ABN is the registration itself (clarified 2026-12-22 after review; until
then the ABN replaced the BIN on Bangladesh invoices). When `bd_collection_agent` is set, the invoice snapshot carries
one extra legal line (`tax.collection_agent`: name, address, BIN) that the console's invoice document prints under the
seller as "Collected on behalf of the seller by <agent legal name>, BIN <bin>" — on Bangladesh invoices only, never on
international ones, never in merchant-facing lists. A credit note carries the same seller line and, under the same
conditions, the same agent line (`tax.issuer`, `tax.collection_agent`; both as at the refund, the regime country from the
invoice's snapshot; both absent on credit notes recorded before 2026-12-22, whose rows print no seller), so a Mushak-6.7
names the same seller as its Mushak-6.3, and the document's credit-note rows print it ("Issued by <legal name>, BIN <bin>"). The tax summary is per `lumetrix` × regime × code × currency ×
month and is still never netted across regimes (C-REV-2). Counsel items CF-01 (who the Bangladeshi tax authority sees as
the supplier when a foreign company sells through a local collection agent) and CF-22 (the cross-border service agreement)
remain open; the adviser's answer may add fields to the agent line but not a second holder.

**Invoice numbering.** `OWL-BD-<year>-<n>` and `OWL-INT-<year>-<n>` stay as separate gapless sequences per rail (the
Bangladesh fiscal year starts in July, the international one in January); numbers already issued never change (D-736).

**Card contingency (D-585 / D-586).** "Stripe on Lumetrix" is simply the one holder's Stripe account now: a Bangladeshi
workspace that moves to the card rail changes **account and rail**, not holder. The contingency's intercompany analysis in
[billing.md §3.10](../architecture/modules/billing.md) (option A, "issuer ≠ holder") is moot; option B stays the design
for its tax reasons (export to an overseas business, GST_EXPORT with evidence).

**Merchant-facing API.** Nothing changes: `pay_providers[].holder_entity`, `legal_issuer.name` and every notice still
say "Lumetrix · Owletly team"; the internal `holder` is still not serialised to merchants (B-01). Ops responses that
carried `holder: patihash` now carry `lumetrix`; `?holder=patihash` on the ops revenue and tax-summary endpoints is a
400 (`holder` accepts `lumetrix` or nothing; a legacy `?holder=bkash|nagad|stripe` is still read as the account filter).

**Data migration** (billing migration `0076_lumetrix_sole_holder.sql`, forward-only, one transaction, counts logged with
`RAISE NOTICE` and in one `platform.audit_log` row `billing.holder.lumetrix_sole_owner`): `billing.token_buckets.holder`
`patihash → lumetrix`; `billing.invoices.legal_issuer->>'entity'` `patiHash → Lumetrix`; closed-month snapshots
(`billing.revenue_months.totals`) have their `holder` / `holder_entity` values rewritten (a closed month is history: its
two holder rows are relabelled, not merged — the account rows and the total are unchanged); billing settings layers
(`platform.module_settings`) with `issuer_bd.entity` / `issuer_intl.entity` = patiHash are rewritten to Lumetrix; the
CHECK on `token_buckets.holder` becomes `holder IN ('lumetrix')`. The helper function the file uses is dropped at its end
(nothing callable is left in the schema), the audit row is written only when a count is non-zero, and re-running the file
moves nothing and writes nothing (`TestLumetrixSoleHolderMigration`). The audit log itself is append-only and keeps the old
values of past events as they were written; relabelled closed months keep their `holder_country` and prose notes as frozen
history (billing.md §3.7 says so for operators).

**Docs and code.** `contracts.HolderPatiHash` is removed; every "patiHash's bKash / Nagad merchant account" wording in
billing, ops, countrypack, the SDK, the ops app and the KB becomes "Lumetrix's settlement account" (the wallet merchant
accounts are Owletly's own, held for Lumetrix). [billing.md](../architecture/modules/billing.md) §3.7 and §3.10,
[ADR-0021](0021-payment-providers.md) and [ADR-0022](0022-tax-per-market-country-locked.md) get a dated note pointing here;
[runbooks/payments.md](../runbooks/payments.md) and [runbooks/tax.md](../runbooks/tax.md) name Lumetrix as the issuer.

### Confirmation

* `contracts` unit test: `HolderOfAccount` answers `lumetrix` for bkash, nagad and stripe and `""` for an unknown
  account; `AccountsOf("lumetrix")` lists the three accounts in fixed order; `patihash` is not a holder.
* Billing migration test on a database migrated to 0075 and seeded with `patihash` rows (a token bucket, an invoice
  snapshot with entity patiHash, a closed month, a settings layer): after 0076 every value reads `lumetrix` / `Lumetrix`,
  the audit row carries the counts, and inserting a `patihash` bucket is refused by the CHECK.
* `TestMigrationsApplyAsNonSuperuserOwner` (production's owner role) stays green.
* Revenue and tax-summary tests: one holder row per currency equal to the currency row; accounts still add up;
  periods still follow each rail's zone (BUG-0548 tests re-pointed at `lumetrix`); `?holder=patihash` is a 400.
* Settings tests: `issuer` and `bd_collection_agent` validate (ABN 11 digits, BIN 9 or 13 digits when set); a Bangladesh
  invoice carries the agent line only when the agent is set, an international one never.

## Pros and Cons of the Options

### 1. Keep two holders, rename the labels

* Good, because no data or report changes.
* Bad, because it contradicts D-1675: patiHash would remain a holder and issuer in the model and in every ops report.
* Bad, because the CF-01 ambiguity (who is the supplier) stays encoded in the product.

### 2. One holder with settlement accounts and an optional agent record (chosen)

* Good, because it is D-1675 as stated; one issuer, one seller of record, one set of books.
* Good, because the account level, the reconciliation and the per-rail tax regimes are untouched.
* Good, because the agent is one legal line, settable without a release, and absent until counsel says it is needed.
* Neutral, because `by_holder` becomes redundant with `by_currency` (kept for the API shape and the reconciliation).
* Bad, because the Bangladesh rail's time zone is now a rail setting that reads like an "issuer" setting (`issuer_bd`
  is a rail profile); the setting names are kept for compatibility and documented as such.

### 3. One holder plus a modelled agent entity

* Good, because an agent's own BIN, remittances and intercompany receivable would be first-class.
* Bad, because it re-creates the second entity D-1675 removed, with new revenue rows and tax splits for a company that
  may never exist.
* Bad, because the agent's books are the agent's, not Owletly's (D-587 spirit: Owletly records what Lumetrix sells).

## More Information

* Decisions: D-1675 (this record), D-1676 (credentials in `.env`), supersedes the holder model of D-545 to D-548 and the
  patiHash branches of D-585 / D-586, D-1023 and CF-01; D-1035 stands.
* Builds on [ADR-0021](0021-payment-providers.md) (rails, providers, contingency), [ADR-0022](0022-tax-per-market-country-locked.md)
  (country-locked tax), [ADR-0027](0027-action-tokens.md) (token revenue), [ADR-0019](0019-country-packs.md) (packs).
* Counsel items still open: **CF-01** (supplier of record for BD VAT when a foreign company sells through a Bangladesh
  collection agent; whether the agent's BIN must appear on the Mushak-6.3), **CF-22** (the service agreement if an agent
  is ever appointed), **Q14 / P1-16** (Lumetrix's Bangladeshi tax exposure; unchanged by this record).
* Revisit when: counsel answers CF-01 (fields of the agent line), a wallet merchant account is opened (the agent record is
  filled in), or SSLCommerz starts collecting Owletly's own invoices (a fourth settlement account under the same holder).
