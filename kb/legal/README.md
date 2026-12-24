# Legal and regulatory research

> Status: **Living** · Owner: Founders (the Owletly team) with counsel; research drafted by engineering · Created 2026-12-02
>
> **Not legal or tax advice.** Everything in this folder is research written by engineers and AI assistants who are not
> lawyers. It records what public sources say, how confident we are, and what Owletly's product does about it. No document
> here settles a legal or tax question. Before any rule here is relied on for live money, tax filings or customer
> commitments, it must be confirmed by a qualified Bangladeshi lawyer or tax adviser (or the adviser for the relevant
> country) and the confirmation recorded in the document's *Counsel status* section.

## Why this folder exists

ADR-0021 (payment providers) accepted market-based rails but gated live money on counsel items, and the founders asked
(2026-12-02) for tax to be country-locked and for the bKash subscription terms and Bangladeshi law to be turned into
product constraints. Product code must never encode a legal conclusion that nobody has checked. This folder is where
the research lives, so that:

* every rate, limit and deadline the product uses has a **source with a URL and an access date**,
* every product constraint traces back to a finding (and every finding to a module and a setting),
* open questions are phrased precisely enough to hand to counsel, and
* the next reviewer can see what changed since the last review.

## Documents

| File | Scope | Status |
|---|---|---|
| [`bangladesh-payments-and-bkash.md`](bangladesh-payments-and-bkash.md) | Bangladesh: bKash merchant products and terms (incl. Subscription Payment, Direct Charge, refunds), Payment and Settlement Systems Act 2024 and licensing, MFS limits, Digital Commerce Operation Guidelines 2021 and Bangladesh Bank escrow rules (shield advance fee), Consumer Rights Protection Act 2009, VAT and SD Act 2012 / Finance Act 2026, Income Tax Act 2023, foreign exchange for paying foreign SaaS, data protection, records. Implications table, questions for counsel, recent changes. | Research, **not reviewed by counsel** (2026-12-02) |
| [`tax-per-market.md`](tax-per-market.md) and [`tax-regimes.proposed.json`](tax-regimes.proposed.json) | Country-locked VAT/GST: Bangladesh VAT (codes, Mushak-6.3, VDS, Owletly's subscription), Australia GST (Lumetrix), the unconfigured catch-all for other countries; machine-readable seed for the build team | Research, proposed, **not reviewed by an adviser** (2026-12-02); owned by the tax research role |
| [`research/retail-vat-and-efd.md`](research/retail-vat-and-efd.md) | Bangladesh retail VAT and fiscal devices for owlERP POS (public beta track B8, D-1689): the Act (ss.51, 52, 63, 107) and the NBR's EFD / SDC orders as reported (the 2018 categories, the 2023 EFDMS and Genex contract, a merchant's own POS through an SDC), what the beta does meanwhile, the question pack for an adviser (Q1 to Q22) and a sized fiscal-device adapter (8-10 days) if integration is confirmed. No legal conclusions. | Research, **not reviewed by an adviser** (2026-12-25) |

**Update 2026-12-03 (v0.4).** The founders asked for a **Bangladesh card contingency**, built dormant ([ADR-0021 v0.4 note](../adr/0021-payment-providers.md)): [`bangladesh-payments-and-bkash.md`](bangladesh-payments-and-bkash.md) has a dated note at its top and questions **Q19 to Q22** (§8 H) for what it depends on (card limits and VAT for a Bangladeshi business paying Lumetrix, the export-GST evidence, a licensed card gateway and the escrow and "marketplace" questions, wallets reached through SSLCommerz). The provider-side research (SSLCommerz; Stripe and Bangladeshi cardholders) is in [`architecture/integrations/`](../architecture/integrations/README.md), not here: it records what the providers document, while this folder records what the law says. The contingency is **not cleared for live money**: counsel's written clearance is a setting the code requires in live mode.

Planned (not written): the Australian legal side beyond GST (Lumetrix as Stripe account holder), the customer-country
VAT/GST position for the international rail in depth, PCI DSS SAQ A confirmation with a QSA, Nagad's merchant terms, SSLCommerz's licence status checked against Bangladesh Bank's list (not verified: the list could not be read, D-597).

## Where this research is used

* **Design:** [ADR-0022](../adr/0022-tax-per-market-country-locked.md) (tax per market, country-locked; the counsel gates G1 to G7 are the questions below) and the dated notes on [ADR-0019](../adr/0019-country-packs.md) and [ADR-0021](../adr/0021-payment-providers.md).
* **Code:** `services/core/internal/platform/taxpack` is seeded from `tax-regimes.proposed.json` and tested against it (`TestParityWithResearchJSON`: **edit the JSON and the Go data together**); shield's advance-fee rules
  (`internal/modules/shield/compliance.go`) and billing's bKash and Nagad settings cite sections of these documents.
* **Operating it:** [`runbooks/tax.md`](../runbooks/tax.md) (change a rate, add a country, filing-support exports, the go-live checklist that records an adviser's review in the *Counsel status* tables here) and [`runbooks/payments.md`](../runbooks/payments.md).

## Conventions

1. **Header block** like every KB document: status, owner, created, last researched, counsel status.
2. **Confidence on every finding:** `P` = read in a primary source (statute, gazette, regulator circular, the provider's
   own documentation or terms); `S` = reputable secondary source (law or accounting firm briefing, national newspaper);
   `W` = weak secondary or search summary only; `C` = sources conflict. A `W` or `C` finding never drives a hard product
   block on its own; it drives a configurable default plus a counsel question.
3. **Sources** are numbered, carry a URL, the publisher, the document date where known and **the date we accessed them**.
4. **Rates, limits and deadlines go into configuration, not code.** Each value carries `source`, `as_of` and
   `verified_by_advisor` (false until counsel signs it off) and is locked to the country it belongs to (a Bangladesh
   rule never applies to a workspace of another country, and vice versa).
5. **Counsel status** section in each document: who reviewed what, when, and with what outcome. Empty means unreviewed.
6. Re-research when a source's next edition is due (for Bangladesh: each June budget / Finance Act, each Bangladesh Bank
   circular affecting payments) and at least every six months.
