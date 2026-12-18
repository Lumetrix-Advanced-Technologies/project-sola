# Tax per market — country-locked VAT / GST for Owletly (Bangladesh, Australia, everyone else)

> **Naming note (2026-12-04).** Written before the product was named owletly ([ADR-0023](../adr/0023-rebrand-to-owletly.md), D-661 to D-664). Names and identifiers in this record were updated mechanically by the full rename ([ADR-0024](../adr/0024-full-rename-to-owletly.md), D-738); nothing else was edited. Older product names such as "owletly books" or "owletly closer" map to owlERP, owlKEEPER and the rest (glossary).

> Status: **Research, proposed** · Owner: Founders (the OWLETLY team) with tax advisers; research drafted by engineering ·
> Created 2026-12-02 · Last researched 2026-12-02 · Counsel status: **not reviewed** (section 10) ·
> Machine-readable companion: [`tax-regimes.proposed.json`](tax-regimes.proposed.json) (the build team seeds configuration from it) ·
> Related: [ADR-0021](../adr/0021-payment-providers.md) counsel item 1, [ADR-0019](../adr/0019-country-packs.md) (tax is pack data),
> [ADR-0007](../adr/0007-money-integer-minor-units.md), [ADR-0008](../adr/0008-immutable-double-entry-ledger.md),
> modules [`books`](../architecture/modules/books.md), [`sales`](../architecture/modules/sales.md), [`billing`](../architecture/modules/billing.md),
> sibling research [`bangladesh-payments-and-bkash.md`](bangladesh-payments-and-bkash.md).
>
> **Not tax or legal advice.** This was written by an engineer doing tax research, not by a tax adviser. It records what
> public sources say on 2026-12-02, how confident we are, and what the product should do about it. No rate, rule or
> classification here is settled. **Verify every item with a qualified adviser in the relevant country** (a Bangladeshi
> VAT consultant for patiHash, an Australian registered tax agent for Lumetrix) before it drives live invoices, returns or
> customer commitments.

Contents: 1 Summary · 2 What "country-locked" means in the product · 3 Bangladesh VAT · 4 Australia GST ·
5 Every other country (the INTL catch-all) · 6 Product constraints for the build team · 7 Code observations ·
8 Uncertainties and conflicts · 9 Questions for founders and advisers · 10 Counsel status · 11 Sources · 12 Change history

**Confidence labels** (same scale as the JSON; the folder README's letters in brackets):
**high** (P) = read in the statute, gazette or an official authority page; **medium** (S) = professional secondary source
(law or accounting firm, ICAB, national newspaper) or an official page seen only as a search extract; **low** (W) = single
weak source, older source or working assumption. A *low* item never drives a hard block; it drives a configurable default
plus a question for the adviser.

---

## 1. Summary

| | Bangladesh (BD) | Australia (AU) | Any other country |
|---|---|---|---|
| Tax | VAT, standard **15 %** (VAT & SD Act 2012 s.15(3)) **high** | GST **10 %** **high** | not configured |
| Registration ID | **BIN** | **ABN** (plus GST registration) | "Tax ID" (free text) |
| Registration threshold | **Tk 50 lakh** / 12 months; turnover tax (4 %) between Tk 30 and 50 lakh **high** | **A$75,000** GST turnover; register within 21 days **medium** | n/a |
| Truncated or other rates a merchant needs | 7.5 % trading stage (goods resold unchanged), 5 % (ITES and a few services), 0 % export, exempt **high** | GST-free, GST-free export, input taxed **medium** | n/a |
| Tax invoice | **Mushak-6.3**, serial per fiscal year, BINs of both parties for B2B input credit **medium** | **"Tax invoice"**, seller ABN, GST amount, buyer identity or ABN at A$1,000+ **medium** | plain "Invoice" plus a warning |
| Consumer price display | VAT-inclusive by convention (MRP) **low** | GST-inclusive single price required (ACL s.48) **medium** | n/a |
| Owletly's own subscription (Flow A) | patiHash → BD merchant: local supply. Default **VAT 15 %**. Possible 5 % (ITES) or **exempt** (registered startup, to 30 Jun 2035). **Limited-company customers withhold the VAT at source (VDS).** | Lumetrix → AU business: **GST 10 %**. Lumetrix → non-resident business outside AU: **GST-free** (s.38-190 item 2), with exceptions | Lumetrix side follows AU rules (usually GST-free). The customer country's VAT/GST is **not computed**: warn, capture tax ID |
| Returns | monthly Mushak-9.1, 15 days after the period (monthly restored 14 Oct 2026) **medium** | BAS (not researched) **low** | n/a |

Three findings matter most for the build:

1. **VDS will change how BD subscription invoices get paid.** Under s.2(21) every **limited company**, and every business
   with turnover of **Tk 10 crore or more**, is a VAT withholding entity. For services on the mandatory VDS list (ITES
   S099.10 at 5 %, "other miscellaneous services" S099.20 at 15 %) they deduct the VAT and pay patiHash only the net
   price. patiHash then gets a **Mushak-6.6** certificate instead of the VAT money. Billing must accept "paid net plus
   VAT withheld" as a fully settled invoice, and the revenue report must not show withheld VAT as unpaid. **medium**
2. **The 15 % default for Owletly's BD subscription cannot under-collect.** A registered person may always pay 15 % instead of
   a truncated rate (s.15(3) second proviso). 5 % (ITES) or exemption (startup) are cheaper for customers but need an
   adviser's sign-off and, for the startup route, a registration patiHash may or may not hold. **high** (the rule) /
   decision needed (which rate applies).
3. **"Country-locked" needs a third state, not two.** Besides BD and AU, every other country must resolve to an explicit
   **UNCONFIGURED** regime. It computes no tax, shows a warning and alerts ops, and never borrows the BD or AU regime
   (section 5.1).

---

## 2. What "country-locked" means in the product

The founders asked (2026-12-02) that "tax should be country locked". Turned into rules the code can enforce (they are
also in the JSON's `conventions.country_lock`):

1. **One selector.** A workspace's tax regime is chosen only by its country (`platform.tenants.country`, resolved through
   the country pack, ADR-0019). It is never chosen by the currency (a BD workspace that sells in USD still uses BD VAT),
   by the billing rail, or by a merchant setting.
2. **Own codes only.** A workspace may only use the rate codes of its own country's regime. A Bangladeshi merchant who
   exports uses BD's `VAT0` (zero-rated export). It never uses the buyer country's rate, and an Australian merchant can
   never pick `VAT15`.
3. **Operators own the rates; merchants pick among them.** Rates, effective dates, invoice rules and labels are global
   operator settings (ops, audited). Merchants choose a default code and per-product codes from their regime, and may
   archive codes they do not use. They cannot edit a statutory rate or create a code outside their regime.
4. **Effective-dated and versioned.** Each rate and rule carries `effective_from` / `effective_to`, `source_url`,
   `verified_at`, `confidence` and `verified_by_adviser` (false until signed off). Documents store the code, rate and
   regime version they were issued with (books already snapshots `tax_rate_bps` per line), so a rate change never
   rewrites an issued invoice.
5. **Changing a workspace's country is a migration, not a setting.** Once any taxed document exists it is an audited ops
   action with a cut-over date. Old documents keep the old regime.
6. **No silent fallback.** A country with no regime resolves to `UNCONFIGURED` (section 5.1), never to BD (the pack's
   default country) or to AU (the Stripe account's country).

**Two different questions** must not be mixed up:

* **Flow B (merchant side):** the merchant's own VAT/GST on its sales and purchases (`sales`, `books`). The merchant's
  country decides it. Owletly computes, the merchant files.
* **Flow A (platform billing):** VAT/GST on Owletly's subscription invoices. The **issuer's** country decides it (patiHash for
  the bKash rail, Lumetrix for the Stripe rail) **together with** the customer's country and status. Those combinations are
  the `platform_billing_rules` in the JSON. The country lock still holds: a BD workspace is only ever billed by the bKash
  account (BD VAT), and every other country is billed by the Stripe account (AU GST rules).

---

## 3. Bangladesh — VAT

**Law.** Value Added Tax and Supplementary Duty Act, 2012 (Act No. 47 of 2012). The NBR published an **Authentic English
Text** in the Bangladesh Gazette on 13 Nov 2025 (S.R.O. 440-Law/2025/326-Mushak), including amendments up to the Finance
Ordinance 2025 [BD-ACT]. Later changes: the **Finance Act 2026** (FY 2026-27, from 1 July 2026) [BD-FA26-TNP, BD-FA26-TCC]
and the **VAT and SD (Amendment) Ordinance 2026**, gazetted 14 Oct 2026 [BD-DS-MONTHLY]. The detail sits in the VAT & SD
Rules 2016 and in SROs. The Rule 40 primary text was **not** obtained; it is summarised from ICAB [BD-ICAB-MANUAL].

### 3.1 Rates

| Code (books) | Rate | Applies to | Source | Confidence |
|---|---|---|---|---|
| `VAT15` | 15 % | Standard rate, any supply without a Third Schedule truncated rate. A registered person may elect 15 % instead of a truncated rate and then keeps input credit | s.15(3) and its second proviso | high |
| `VAT7_5` (new) | 7.5 % | **Trading stage**: local supply of goods by a *trader* (resale without changing the goods). Raised from 5 % by Ordinance No. 01 of 2025. Medicines 3 % and petroleum 2 % at trading stage (not seeded). Finance Act 2026 lets **online retail** pay 7.5 % or 15 % without the Mushak-4.3 coefficient | Third Schedule para (3) [BD-ACT]; FA 2026 general order [BD-FA26-TNP] | high / medium |
| `VAT5` | 5 % | **ITES (S099.10)**, Internet agency (S012.14), and from FY27 **online advertisement (S007.20)** | Third Schedule Table-1 Part-B [BD-ACT]; S007.20 [BD-FA26-TNP] | high / medium |
| `VAT0` | 0 % | **Zero-rated**: export of goods (s.23); export of services, i.e. services to a non-resident outside Bangladesh not tied to land or goods in Bangladesh (s.24(5), (6)) | ss.21, 23, 24 | high |
| `VATEX` | exempt | First Schedule (s.26) and exemption SROs, e.g. **registered startups until 30 June 2035** (SRO 147/2026) and content creators/freelancers until 30 June 2029 | s.26 [BD-ACT]; SROs [BD-FA26-TNP] | high / medium |
| `VAT15P`, `VAT7_5P` (new), `VAT5P`, `VATEXP` | 15 / 7.5 / 5 / 0 % | Purchase side (input VAT). Credit needs a Mushak-6.3 naming **both** parties with their BINs (s.46(1)(f)) | s.46 | high (15 %); low (whether VAT charged at a truncated rate is creditable to the buyer) |

Truncated rates (7.5 %, 5 %) cost the **supplier** its input credit on the related purchases (s.46(1)(l)). That is why
s.15(3) lets a registered person choose 15 % instead.

**Deleted heading worth knowing:** S099.60, "sale of goods online" at 5 %, was removed by the Finance Ordinance 2025
(from 1 July 2025), so online sales fell back to the general rules [BD-ACT footnote; search reports]. The FY27 general
order then let online retailers use 7.5 % or 15 %, and taxes online **marketplaces** at 15 % on their commission or fee
only [BD-FA26-TNP]. Owletly is not a marketplace: the merchant is the merchant of record (ADR-0021).

### 3.2 Registration, enlistment, turnover tax

* **Registration threshold Tk 50 lakh** of turnover in any 12 months (s.2(57)). It was cut from Tk 3 crore by the VAT & SD
  (Amendment) Ordinance 2025, Ordinance No. 01 of 2025, with effect from **9 Jan 2025**. **high**
* **Enlistment threshold Tk 30 lakh** (s.2(48)). Between Tk 30 and 50 lakh the person enlists and pays **turnover tax at
  4 %** of turnover (s.63), with **no** input credit (s.63(4)). From FY27 enlistment is automatic through eVAT within 30
  days [BD-FA26-TNP]. The Government may switch turnover tax to fixed amounts by gazette (cap Tk 2,00,000); until it does,
  4 % applies. **high** / medium.
* **Turnover excludes** exempt supplies, sales of capital assets, sale of the business and closing-down supplies.
* **BIN everywhere (FY27):** a BIN or enlistment certificate is now required to **open an MFS merchant account** (bKash,
  Nagad, ...), open business bank accounts, take loans and renew trade licences (VSA s.4(3) as amended) [BD-FA26-TNP,
  BD-DS-MFS-BIN]. **medium.** This touches Flow B onboarding: a merchant enabling bKash checkout must already have a BIN or
  an enlistment certificate. It is a bKash KYC matter, but Owletly should ask for it up front.

Statuses the BD regime needs per merchant (books setting, merchant-declared and operator-visible): `below_enlistment`
(no VAT on invoices), `enlisted_turnover_tax` (no VAT on invoices; turnover tax invoice, Mushak-6.9 **medium**),
`registered_vat` (VAT, Mushak-6.3), `registered_startup_exempt` (exempt, no VDS by customers).

### 3.3 Owletly's own subscription: patiHash → Bangladeshi merchants (Flow A, bKash rail)

**What it is for VAT:** a supply of a service by a resident (s.17(1)(a)), so it is made in Bangladesh and taxable at
15 % unless a truncated rate or an exemption applies. **high**

**Which rate: decision required.** Three candidates, all in the JSON as `alternative_rate_codes`:

| Option | Rate | When it would apply | Risk |
|---|---|---|---|
| `VAT15` (proposed default) | 15 % | Always permitted: a registered person may pay 15 % instead of a truncated rate (s.15(3) proviso 2) | Customers below VAT registration pay more. Registered customers can credit it |
| `VAT5` | 5 % | If an adviser confirms the subscription is **ITES (S099.10)**. The published ITES lists include "IT support and software maintenance", "website services", "software development and customization" and (in one source) "automated services rendered by internet or electronic network" [BD-ITES-LIST]. Sources disagree on whether SaaS is in it | Under-collection if the classification is wrong. patiHash loses input credit (s.46(1)(l)) |
| `VATEX` | exempt | While patiHash is a **registered startup** (ITA 2023 Eighth Schedule Part 2: company with turnover up to Tk 100 crore, innovative or deep-tech) under **SRO 147/2026, to 30 June 2035**. Conditions: records kept in ERP or NBR-approved VAT software, submissible electronically; customers must **not** deduct VDS [BD-FA26-TNP] | Needs the registration. Exempt means patiHash cannot reclaim input VAT. Clean for customers |

**VAT deduction at source (VDS).** This affects collection directly. **medium**

* **Withholding entities** (s.2(21)): government bodies; NGOs approved by the NGO Affairs Bureau or the Department of
  Social Services; banks, insurers and similar; schools of secondary level and above; **any limited company**; and **any
  person or institution with turnover of Tk 10 crore or more**. **high** (the list)
* They must withhold VAT from payments for supplies that are not exempt or zero-rated (s.49). Under the VDS Guidelines
  (2021, replaced by the **VDS Guidelines 2025**, SRO 182/AIN/2025/310-Mushak of 27 May 2025) withholding is mandatory for
  the **listed service codes, whatever rate the supplier charges**. The list includes **S099.10 ITES at 5 %** and
  **S099.20 other miscellaneous services at 15 %**. Services not on the list are not subject to VDS [BD-ICAB-MANUAL,
  BD-VDS-2025]. **medium**: the 2025 list was seen only as a summary of changes.
* The supplier gets the net price plus a **Mushak-6.6** certificate (issued within 3 working days of the withholder's return,
  per the 2025 Guidelines). It then makes a **decreasing adjustment** in the period of payment or the next **6** tax
  periods (s.50, as amended by the Finance Ordinance 2025). Without the certificate there is no adjustment (s.50(3)).
* **Exceptions:** supplies by registered startups (customers must not deduct VDS); invoices from PKI or POS machines that
  show the buyer's name and BIN; exempt and zero-rated supplies.

Product consequence (constraint C-BD-3 in section 6): a BD subscription invoice can be settled as **net price paid by
bKash + VAT withheld (Mushak-6.6 reference)**. Until the certificate arrives the VAT part stays "VAT withheld, certificate
pending"; it is not an unpaid balance that triggers dunning. The amount the customer must pay by bKash is the invoice total
minus the VAT when the customer declares it is a withholding entity.

**Invoice.** patiHash, once VAT-registered, issues a Mushak-6.3 for each subscription invoice (section 3.4). Capture the
merchant's **legal name, address and BIN** at checkout of a paid plan. Without the BIN the merchant cannot claim input
credit (s.46(1)(f)), and above Tk 25,000 the invoice must show it.

**Timing.** s.51: the tax invoice is issued **on or before** the date tax becomes payable. When VAT falls due for a
subscription billed in advance (invoice, payment or period start) was not researched. Proposal: issue the Mushak-6.3 at
invoice issue (billing already issues gapless invoices). **low**

### 3.4 Tax invoice — Mushak-6.3

Source: s.51 [BD-ACT]; VAT & SD Rules 2016 Rule 40 as summarised by ICAB [BD-ICAB-MANUAL]. **medium**

Required particulars:

1. form reference **Mushak-6.3** and title **Tax Invoice / কর চালানপত্র**;
2. invoice **serial number, numbered per fiscal year** (1 July – 30 June), unbroken;
3. **date and time** of issue;
4. supplier **name, address and BIN**;
5. buyer **name, address and BIN**, required on the invoice where the supply's value is **above Tk 25,000**. The buyer
   needs them on the invoice **at any value** to claim input credit (s.46(1)(f));
6. description of the goods or services; 7. quantity;
8. value of supply **excluding VAT**; 9. **VAT rate**; 10. **VAT amount** (and supplementary duty, if any);
11. total of value plus VAT;
12. authorised signature. **Electronic Mushak-6.3** and electronic preservation are allowed from FY27 (VSA s.107, Rule 40
    as amended) [BD-FA26-TNP].

Also: keep tax documents for **5 years**. Purchases and sales above **Tk 2 lakh** are listed on **Mushak-6.10** with the
return (**medium**). From FY27 **MFS notifications or statements are recognised as Mushak-6.3** [BD-FA26-TNP]. Read
literally, a bKash payment notification could stand as the buyer's tax invoice for small purchases. The scope is unclear
(**low**), so Owletly should still issue its own Mushak-6.3.

**Credit and debit notes — Mushak-6.7 / 6.8 (s.52, high).** Each must carry: its own serial number, date and time; the
supplier's name, address and BIN; the **serial number, date and time of the original tax invoice**; the nature of the
adjustment; the effect on VAT; and, **if the VAT effect exceeds Tk 5,000**, the recipient's name, address and BIN
(otherwise it cannot support a decreasing adjustment).

### 3.5 Inclusive pricing, rounding, returns

* **Inclusive display:** consumer prices in Bangladesh are conventionally VAT-inclusive (MRP). `sales.vat_inclusive`
  defaults to `true`. No VAT-law rule requiring inclusive display was located; MRP rules in s.58 concern special schemes.
  **low.** B2B tax invoices show value excluding VAT plus VAT, as Mushak-6.3 lists them separately.
* **Rounding:** no statutory per-line rounding rule was found. Proposal: VAT per line in poisha, **half up** (half away
  from zero for credits), matching books' D-035. **low.** See section 7 for the current mismatch with `sales`.
* **Returns:** Mushak-9.1, **monthly**, due within **15 days** of the period's end (20 days for government bodies, banks,
  insurers and zero-return filers). The Finance Act 2026 moved returns to quarterly from 1 July 2026, and the **VAT and SD
  (Amendment) Ordinance 2026, gazetted 14 Oct 2026, restored monthly returns**. The NBR extended the July–September 2026
  returns to 25 Oct 2026 [BD-DS-MONTHLY]. All returns are online through eVAT. **medium**

### 3.6 Merchant-side defaults (Flow B, books and sales)

Seed for a BD workspace (JSON `merchant_defaults`): `VAT15`, `VAT7_5`, `VAT5`, `VAT0`, `VATEX`, `VAT15P`, `VAT7_5P`,
`VAT5P`, `VATEXP`. Today books seeds all of these except `VAT7_5` / `VAT7_5P`.

* **Default sales code by status:** `registered_vat` → `VAT15`; `registered_startup_exempt` → `VATEX`;
  `below_enlistment` / `enlisted_turnover_tax` → no VAT (rate 0, the invoice is not titled "Tax Invoice"). `sales`'
  existing `default_tax_bps = 0` ("VAT-exempt SME") is the right default for small f-commerce sellers.
* **Resellers.** Most f-commerce sellers buy and resell unchanged goods: once registered they are *traders* and the
  **7.5 % trading-stage rate** (or 15 % by election) is the realistic default. A merchant who manufactures or transforms goods
  uses 15 %. Owletly cannot know which applies, so onboarding should ask ("Do you make or modify the products you sell?").
  **medium**
* **Threshold monitor:** books should warn when trailing-12-month turnover crosses **Tk 30 lakh** (enlist within 30 days) and
  **Tk 50 lakh** (register). This is a cheap, high-value feature.
* **Delivery charges:** the VAT treatment of a separately charged delivery fee was not researched; books'
  `delivery_tax_bps = 0` stays a merchant choice. **low**
* **Mushak-9.1 mapping:** books maps codes to Mushak-9.1 notes ("illustrative mapping" in `coa.go`). Confirm against the
  current form before any return export is built.

### 3.7 Not for Owletly's BD billing, but for awareness

* **Imported services** (a BD merchant paying foreign SaaS): from 1 July 2026 a flat **15 %** (except First Schedule
  items), deducted by the remitting bank, whose challan doubles as the Mushak-6.3 (SRO 258/2026). Relevant to merchants'
  books, not to Owletly's own billing (patiHash is local). **medium**
* **Digital permanent establishment** (income tax, not VAT): a non-resident with **100,000 or more** digital customers in
  Bangladesh is treated as having a PE (ITA 2023 as amended by FA 2026). Under the country lock Lumetrix never bills BD
  workspaces. **medium**

---

## 4. Australia — GST

**Law.** A New Tax System (Goods and Services Tax) Act 1999; ATO guidance and rulings. **Caveat:** ATO and AustLII pages
returned HTTP 403 to the research tool. ATO facts below come from ATO page extracts in search results, plus Treasury's 2015
explanatory material (text extracted) [AU-EM-2015]. Re-read the ATO pages directly before relying on them.

### 4.1 Rate and registration

* **GST 10 %** on taxable supplies. **high**
* **Register** when **GST turnover** is **A$75,000 or more** (A$150,000 for non-profits), current (this month plus the
  previous 11) or projected (this month plus the next 11), **within 21 days** [AU-REGISTER]. **medium**
* Holding an ABN is separate from being registered for GST. A business that is not registered **must not** charge GST or
  issue tax invoices. The AU regime needs `not_registered` / `registered_gst` statuses.

### 4.2 Tax invoice

From the ATO "Tax invoices" page [AU-TAX-INVOICE] (**medium**):

1. words showing it is intended to be a **tax invoice** (use the title "Tax invoice");
2. **seller identity** and 3. **seller ABN**; 4. **date of issue**;
5. brief **description** of each item, including **quantity and price**;
6. **GST amount** payable (or, if every item is taxable, a statement that the total price includes GST);
7. the **extent to which each sale is taxable**;
8. for sales of **A$1,000 or more**: the **buyer's identity or ABN**.

A buyer needs a tax invoice to claim a GST credit on purchases above **A$82.50** (GST-inclusive). A seller must provide one
within **28 days** of a request. No statutory numbering format; Owletly billing's gapless `OWL-INT` sequence is fine.
**Adjustment notes** (credits, refunds) need similar details referencing the original invoice; not researched in depth.
**low**

### 4.3 Rounding and price display

* **Rounding** [AU-TAX-INVOICE]: with one taxable sale on an invoice, round the GST to the nearest cent, **0.5 cent
  up**. With several, use either the **total invoice rule** (sum the unrounded GST, then round the total, 0.5 up) or the
  **taxable supply rule** (round each sale's GST). books' `tax_rounding = global` plus half-away-from-zero matches the total
  invoice rule. **medium**
* **Consumer prices must include GST.** The Australian Consumer Law s.48 single price rule requires a single total price
  including taxes and unavoidable fees. Prices shown **only to businesses** need not include GST [AU-ACCC-PRICE].
  **medium.** So: AU merchants' storefront and checkout prices are GST-inclusive by default. Owletly's own subscription prices
  to AU businesses may be shown ex-GST with GST on the tax invoice. If the pricing page can be seen by sole traders who
  are consumers, show GST-inclusive or both.

### 4.4 Lumetrix → Australian businesses (Flow A, Stripe rail)

A subscription supplied by an Australian company to an Australian business is a **taxable supply: GST 10 %**, while
Lumetrix is registered for GST (mandatory once its GST turnover reaches A$75,000). Lumetrix issues a tax invoice showing its
ABN, and the customer's ABN or name on invoices of A$1,000 or more. **high** (the rate) / medium (the invoice details).

### 4.5 Lumetrix → businesses outside Australia (Flow A, Stripe rail)

**GST-free** as an export of services under **s.38-190(1) item 2**: a supply of a thing other than goods or real
property, **made to a non-resident who is not in Australia when the thing supplied is done**, where the supply is not
work on goods in Australia and not connected with Australian real property [AU-EM-2015 §2.129, AU-GMTAX, AU-GSTR-2025-1].
**medium.** Conditions and traps:

* **The customer must be a non-resident and "not in Australia".** An overseas company with a branch or fixed place of
  business in Australia can itself be "in Australia". An Australian-incorporated customer is a resident, so GST 10 %
  applies.
* **s.38-190(3):** not GST-free if the supply is under an agreement with a non-resident **and is provided, or the agreement
  requires it to be provided, to another entity in Australia**. Example: a UK company's subscription used by its
  Australian subsidiary's staff. **ATO GSTR 2025/1** (replacing GSTR 2005/6) explains this, including apportionment where
  use is partly in Australia [AU-GSTR-2025-1, AU-KS-2025]. **medium**
* **s.38-190(3A) carve-outs** (from the 2016 cross-border amendments) keep the supply GST-free where the Australian entity it
  is provided to is **GST-registered**, or is an **employee or officer** of a potentially chargeable entity, or of the
  non-resident recipient whose acquisition is solely for a creditable purpose. The supplier must hold **"sufficient
  documentary evidence"** [AU-EM-2015 §2.131–2.145]. **medium**: the exposure-draft text was read, not the enacted
  section.
* **Evidence Owletly must keep:** customer country, business status, tax ID, billing address and, ideally, a declaration that
  the service is not provided to an entity in Australia. Stripe's customer object can hold these; billing should store them
  on the invoice snapshot.

**Customer-side reverse charge.** The overseas business customer normally accounts for its own country's VAT/GST on
services bought from abroad (reverse charge: EU, UK, India for business recipients, and others). Some countries put duties
on the **foreign supplier**: a reverse-charge notice on the invoice, or local registration when the customer is a
**consumer** (EU non-Union OSS from the first euro, UK digital services, India OIDAR to consumers). **low**: not researched
per country. Section 5 sets the product default.

**Australian customers buying from abroad** (awareness, for AU merchants' books): a GST-registered Australian business that
buys offshore services not wholly for a creditable purpose pays GST itself under the **Division 84 reverse charge**
(s.84-5) [AU-DIV84]. **medium**

### 4.6 Merchant-side defaults (Flow B, books)

Seed for an AU workspace: `GST10` (sales, BAS G1/1A), `GST_FREE` (G1/G3), `GST_EXPORT` (G1/G2), `INPUT_TAXED` (G1/G4),
`GST10P` (non-capital purchases, G11/1B), `GST10_CAP` (capital purchases, G10/1B), `GST_FREE_P`. `INPUT_TAXED_P` (GST
paid, no credit) waits until books can expense non-creditable GST. BAS labels are from the researcher's knowledge. **low**
`GST_FREE`, `INPUT_TAXED`, `GST10_CAP`, `GST_FREE_P` and `INPUT_TAXED_P` had no source in this research; since 2026-12-13
they cite the GST Act itself on legislation.gov.au (Divisions 38 and 40, s.9-5(d), s.11-5, s.11-15(2)(a), s.11-25,
s.9-70, opened that day; BUG-0562). The capital / non-capital split (G10) is the ATO's BAS instructions, still not
re-read (ATO pages answer HTTP 403).

* Default sales code: `registered_gst` → `GST10`; `not_registered` → none, and the invoice is titled "Invoice", not "Tax
  invoice".
* Checkout and storefront prices: **GST-inclusive** (ACL s.48).
* Threshold monitor: warn a `not_registered` merchant whose current or projected 12-month turnover reaches A$75,000.
* The books chart template names accounts 2210 and 1170 "VAT ... (Mushak)". An AU chart template should call them "GST
  collected" and "GST paid" (country pack data, ADR-0019).

---

## 5. Every other country (the INTL catch-all)

### 5.1 Default behaviour: `UNCONFIGURED`

For a workspace whose country has no configured regime (today: every country except BD and AU):

* **No tax is computed** (effective rate 0). Merchants **cannot create tax codes** until an operator activates a regime for
  that country. This prevents ad-hoc rates that look official.
* **Documents** are titled **"Invoice"**, never "Tax invoice", show no tax registration label, and carry a footer: *"No
  tax has been calculated on this document. Tax rules for {country} are not configured in Owletly."*
* **Console banner** for the merchant: *"Tax is not configured for {country}. Owletly is not calculating VAT, GST or sales
  tax on your sales or invoices. Check your obligations with a local tax adviser."*
* **Ops alert** (ops module): a workspace is active in a country without a regime. An operator either configures the
  regime or records an explicit "no indirect tax" regime (as for Hong Kong).
* **Never** fall back to BD (the pack's default country) or AU (the Stripe account's country). **Never** infer a regime
  from the currency or the billing rail.
* **Platform billing** (Lumetrix, Stripe rail): Lumetrix's side follows the AU rules (usually `GST_EXPORT`). The customer
  country's VAT/GST is **not computed**. At sign-up for a paid plan, capture **business status and tax ID**; show a
  reverse-charge note only once an adviser approves the wording for that country; and **hold consumer (non-business)
  sign-ups for review**, because foreign suppliers of digital services to consumers often must register locally, sometimes
  with no threshold.

This is a product-safety default, not a legal conclusion that no tax is due. **medium**

### 5.2 Likely next markets (headline only, all `not_configured`)

These countries already have currency and time-zone defaults in `countrypack/packs.go`. Rates are headlines for planning,
not configuration. Each needs its own regime entry and an adviser before activation.

| Country | Tax | Headline | Note | Confidence |
|---|---|---|---|---|
| India (IN) | GST | 18 % standard (SaaS/OIDAR), 5 % merit, 40 % demerit | Two-rate structure from 22 Sep 2025; foreign OIDAR to consumers must register | medium |
| Pakistan (PK) | Sales tax | 18 % federal (goods); services provincial 15–16 % | Per-province regimes (SRB, PRA, KPRA, BRA, ICT); IT services often reduced | low |
| UAE (AE) | VAT | 5 % | | medium |
| United Kingdom (GB) | VAT | 20 % (5 %, 0 %) | Registration £90,000; reverse charge for business customers | medium |
| United States (US) | State and local sales tax | varies | No federal VAT; SaaS taxability and nexus vary by state: needs a tax engine or provider | low |
| New Zealand (NZ) | GST | 15 % | | medium |
| Singapore (SG) | GST | 9 % | | medium |
| Malaysia (MY) | SST | service tax 8 % (incl. digital services); sales tax 10 % | Not a VAT | medium |
| Thailand (TH) | VAT | 7 % (statutory 10 %) | Reduction extended to 30 Sep 2026; status after that not verified | low |
| Canada (CA) | GST/HST (+PST/QST) | 5 % federal | Per-province | low |
| Japan (JP) | Consumption tax | 10 % (8 % reduced) | | low |
| Hong Kong (HK) | none | — | Configure an explicit "no indirect tax" regime | medium |
| EU members (DE, FR, NL, ES, IT, IE) | VAT | 19 / 20 / 21 / 21 / 22 / 23 % | One regime per member state; reverse charge B2B; non-Union OSS for consumers | low |

---

## 6. Product constraints for the build team

Each constraint is testable, and each traces to a finding above. Numbers are referenced from the module docs.

**Country lock (all regimes)**

* **C-LOCK-1** — The tax regime is resolved from the workspace country only (`countrypack` → regime). Unit test: a BD
  workspace with currency USD resolves `BD_VAT`; an AU workspace billed in USD resolves `AU_GST`; `KE` resolves
  `UNCONFIGURED`.
* **C-LOCK-2** — Creating or importing a tax code whose regime country differs from the workspace country is rejected
  (422 `tax_regime_mismatch`). Statutory code rates are not editable by merchants (403); operators edit them through
  global settings with an audit entry.
* **C-LOCK-3** — Rates are effective-dated; issued documents keep their rate snapshot; a rate edit never changes posted
  entries (ADR-0008).
* **C-LOCK-4** — `UNCONFIGURED` behaviour exactly as section 5.1: zero tax, "Invoice" title, footer, banner, ops alert, no
  merchant-created codes.
* **C-LOCK-5** — Changing `platform.tenants.country` once any taxed document exists is an ops-only migration action with a
  cut-over date (not a profile edit).

**Bangladesh**

* **C-BD-1** — Seed `VAT7_5` and `VAT7_5P` alongside the existing BD codes. Keep codes stable; names in English and Bangla.
* **C-BD-2** — Merchant VAT status (`below_enlistment` | `enlisted_turnover_tax` | `registered_vat` |
  `registered_startup_exempt`) drives the default code, the document title (Tax Invoice Mushak-6.3 versus plain invoice)
  and whether BIN fields are required.
* **C-BD-3** — Billing (bKash rail) supports **VDS settlement**: the customer declares "withholding entity"; the amount due by
  bKash is total minus VAT; the VAT part is "withheld, certificate pending" until a Mushak-6.6 number and date are recorded;
  it never triggers dunning or suspension; revenue reports count it as paid VAT, not receivable.
* **C-BD-4** — BD subscription invoices carry every Mushak-6.3 field (section 3.4), numbered per fiscal year (July–June).
  Buyer legal name, address and BIN are captured before the first paid invoice and are required when the invoice value
  exceeds Tk 25,000.
* **C-BD-5** — Credit notes against BD invoices carry the Mushak-6.7 fields (s.52). Recipient BIN is required when the VAT
  effect exceeds Tk 5,000.
* **C-BD-6** — Owletly's BD subscription rate code is an **operator setting** (`billing.tax.bd_rate_code`, default `VAT15`,
  allowed `VAT15` | `VAT5` | `VATEX`) with `verified_by_adviser` and a note. Never hard-coded.
* **C-BD-7** — Flow B bKash onboarding asks for the merchant's BIN or enlistment certificate number (FY27 s.4(3)), as
  information, not a hard block (bKash enforces its own KYC).
* **C-BD-8** — books threshold monitor: warn at Tk 30 lakh and Tk 50 lakh trailing-12-month turnover.

**Australia**

* **C-AU-1** — Seed the AU codes (section 4.6); AU workspaces default to GST-inclusive storefront prices.
* **C-AU-2** — Lumetrix subscription invoices to AU customers: title "Tax invoice", Lumetrix ABN, GST per line or total,
  buyer ABN or name at A$1,000 or more; half-cents round up.
* **C-AU-3** — Subscriptions to customers outside AU: `GST_EXPORT` only when billing holds customer country ≠ AU, a
  business status, and no Australian establishment declared. Otherwise `GST10` until an operator reviews. The evidence is
  stored on the invoice snapshot.
* **C-AU-4** — `not_registered` AU merchants never get "Tax invoice" documents or GST codes applied.

**Revenue reporting (links to the founders' revenue request)**

* **C-REV-1** — Platform revenue (by holder account: bKash/patiHash, Stripe/Lumetrix; by currency; total in a reporting
  currency) is reported **net of VAT/GST**. Output VAT/GST is a liability of the issuing entity, not revenue. VAT withheld
  at source by BD customers is part of the VAT line, not a revenue shortfall.
* **C-REV-2** — Tax totals are reported per issuing entity and per regime, never netted across BD VAT and AU GST.

---

## 7. Code observations (from reading the repository, not legal findings)

1. **Rounding modes differ between `sales` and `books`.** `sales/pricing.go` computes per-line VAT with banker's rounding
   (half to even, via `platform/money`). books uses half away from zero (D-035). Orders are not affected end to end,
   because books posts the order's own tax amounts (`orders.go` copies `TaxMinor`). But for AU workspaces the ATO rule
   rounds **0.5 cent up**: an exclusive-priced A$10.05 line has GST 100.5 cents, which `sales` rounds to A$1.00 and the
   ATO rule to A$1.01. Proposal: rounding becomes regime data (`half_up` for AU and, by proposal, BD), applied in `sales`
   pricing. Severity: S4 (one cent, exact-half cases only).
2. **billing computes no tax** (billing.md §12 item 5: "invoice lines are net prices; the issuer's `tax_id` is a setting").
   Constraints C-BD-3/4/6 and C-AU-2/3 are new billing work.
3. **The books chart template is BD-worded** for tax accounts ("VAT output payable (Mushak)"). AU workspaces would see
   Mushak labels. Country pack data should own account names (ADR-0019 lists the chart template as pack data).
   *Resolved:* the regime's `TaxAccountNames` name accounts 2210 / 1170 (AU "GST collected" / "GST paid", UNCONFIGURED
   "Tax collected (output)" / "Tax paid (input)"), and older charts still carrying another regime's names are renamed
   (BUG-0498, 2026-12-12).
4. **Tax code regex** (`^[A-Z][A-Z0-9_]{1,19}$`) accepts every proposed code (validated by script on 2026-12-02).

---

## 8. Uncertainties and conflicts

| # | Item | Why uncertain | Effect if wrong |
|---|---|---|---|
| U1 | Is Owletly's subscription ITES (5 %)? | Old ITES lists; one source adds "automated services by internet"; others say SaaS is 15 % | Under-collection at 5 %; hence the 15 % default |
| U2 | Is patiHash a registered startup (SRO 147/2026)? | Unknown registration status; SRO seen only through a law-firm briefing | Exempt route not available without it |
| U3 | Current VDS mandatory list (2025 Guidelines) | Full 2025 list not read; the 2021 list was read via ICAB; 2025 changes via a summary deck | Whether customers withhold 5 % or 15 %, or nothing |
| U4 | Rule 40 particulars and the Tk 25,000 buyer-detail threshold | ICAB manual covers Finance Act 2023; Rule 40 primary text not obtained; FY27 amended Rule 40 | Missing or extra invoice fields |
| U5 | Return periodicity | **Sources conflict:** FA 2026 made returns quarterly; the 14 Oct 2026 ordinance restored monthly [BD-DS-MONTHLY]. The sibling doc `bangladesh-payments-and-bkash.md` §1 item 6 agrees (monthly, the ordinance reversing the FA 2026 rule) since 2026-12 (BUG-0499) | Wrong return calendar in books |
| U6 | Buyer's credit for VAT charged at a truncated rate (7.5 %, 5 %) | s.46 restricts the supplier; the buyer side was not confirmed | `VAT7_5P` / `VAT5P` may need to be non-creditable |
| U7 | AU facts from search extracts | ATO and AustLII fetches were blocked (403) | Small wording differences on invoice rules |
| U8 | s.38-190(3A) enacted wording | Exposure-draft explanatory material read, not the enacted section | Edge cases for customers with Australian staff |
| U9 | Customer-country obligations for Lumetrix sales abroad | Not researched per country | B2C sales may trigger foreign registration |
| U10 | BIN format | Not confirmed | Over-strict validation; hence loose validation |
| U11 | MFS statement as Mushak-6.3 | Scope unclear from secondary source | Over-reliance on bKash receipts |

---

## 9. Questions for founders and advisers

**For the founders**

1. Is patiHash (or will it be) a **registered startup** under the ITA 2023 Eighth Schedule? If yes, BD subscriptions may
   be VAT-exempt to 30 June 2035 and customers would not withhold VAT. If no, do we want it?
2. Is patiHash **VAT-registered** (BIN) today? Its own turnover crosses Tk 50 lakh quickly at scale. Until it is registered
   it cannot issue Mushak-6.3, and limited-company customers may refuse to pay an unregistered supplier (s.49(2)).
3. Is Lumetrix **registered for GST**, and does it want to bill AU customers in AUD with GST from day one?
4. Will Owletly sell to **consumers / sole traders without a tax ID** outside BD and AU? If not, we can require a business tax
   ID at paid sign-up and keep the international position B2B.
5. Owletly's books keeps records "in ERP" for merchants. Do we want to pursue **NBR approval as VAT software**? It is a condition
   of the startup exemption for our startup customers and a likely sales point.

**For the Bangladeshi VAT adviser**

6. Correct service code and rate for a B2B software subscription supplied by a BD company to BD businesses: S099.10 ITES
   (5 %), S099.20 (15 %), or another? Is VDS mandatory for it, and at what rate?
7. With the 15 % election under s.15(3), does patiHash keep input credit while customers withhold the full VAT?
8. Current Rule 40 particulars after FY27 (buyer-detail threshold, electronic signature, QR or other e-invoice elements).
9. When does VAT fall due on a subscription invoiced in advance and paid later by bKash?
10. Can a merchant's buyer credit VAT charged at the 7.5 % trading-stage rate?
11. Treatment of delivery charges billed by f-commerce merchants (separate supply or part of the goods?).

**For the Australian tax agent**

12. Confirm s.38-190 item 2 treatment for Lumetrix's SaaS subscriptions to overseas businesses, and the evidence we should
    keep (tax ID, declaration of no Australian establishment).
13. Invoicing obligations, if any, for reverse-charge notices toward EU, UK, Japan and India business customers.
14. Whether Lumetrix sales to overseas **consumers** would create registration obligations in specific target markets.

---

## 10. Counsel status

| Date | Reviewer | Scope | Outcome |
|---|---|---|---|
| — | — | — | Not reviewed. Every entry in `tax-regimes.proposed.json` has `verified_by_adviser = false` by implication |

---

## 11. Sources

All accessed **2026-12-02**. "Fetched" = full text read; "extract" = seen through search-result extracts only.

**Bangladesh**

* [BD-ACT] Value Added Tax and Supplementary Duty Act, 2012, Authentic English Text, S.R.O. 440-Law/2025/326-Mushak,
  Bangladesh Gazette Extraordinary, 13 Nov 2025 — <https://www.dpp.gov.bd/upload_file/gazettes/59282_45242.pdf> (fetched;
  sections 2(18), 2(21), 2(48), 2(57), 15, 16, 17, 21–24, 26, 46, 49–53, 63, First and Third Schedules read)
* [BD-NBR-PR] NBR press release on the Authentic English Text —
  <https://nbr.gov.bd/uploads/public-notice/Press_Release_on_Publication_of_Authentic_English_Text_of_Value_Added_Tax_Act,_2012_and_Customs_Act,_2023.pdf> (extract)
* [BD-FA26-TNP] Tuhin & Partners, *The Finance Act 2026: A Practitioner's Guide*, July 2026 —
  <https://tnp.legal/wp-content/uploads/2026/07/TNP_Finance_Act_2026_Briefing.pdf> (fetched; Part 3 VAT)
* [BD-FA26-TCC] The Corporate Consultancy, *Changes in Budget 2026-27* —
  <https://www.thecorporateconsultancy.com/uploads/resources/1781334629Changes%20in%20Budget%202026-27.pdf> (fetched)
* [BD-DS-MONTHLY] The Daily Star, "Govt restores monthly VAT returns", 16 Oct 2026 —
  <https://www.thedailystar.net/business/economy/news/govt-restores-monthly-vat-returns-4299721> (fetched)
* [BD-DS-MFS-BIN] The Daily Star, "Govt to make BIN mandatory for MFS merchants", 9 Jun 2026 —
  <https://www.thedailystar.net/business/economy/news/govt-make-bin-mandatory-mfs-merchants-4193956> (fetched)
* [BD-DS-FY27] The Daily Star, "Budget FY27: who stands to win and lose from tax changes", 11 Jun 2026 —
  <https://www.thedailystar.net/business/bangladesh-budget-2026-27/news/budget-fy27-who-stands-win-and-lose-tax-changes-4195716> (fetched)
* [BD-ICAB-MANUAL] ICAB, *Tax Planning & Compliance Study Manual*, VAT portion (covering Finance Act 2023) —
  <https://www.icab.org.bd/icabadmin/uploads/ckeditor/36051.%20b)%20%20CA%20PL-%20Tax%20Palnning%20&%20Compliance%20Manual%20(Indirect%20Tax-VAT%20Portion).pdf> (fetched)
* [BD-VDS-2025] ACNABIN (hosted by ICAB), *Important changes in VAT Deduction & Collection at Source by the Finance
  Ordinance 2025* (VDS Guidelines 2025, SRO 182/AIN/2025/310-Mushak, 27 May 2025) —
  <https://www.icab.org.bd/icabadmin/uploads/ckeditor/5679Changes_in_VDS_2025-26.pdf> (fetched)
* [BD-ITES-LIST] Global VAT Compliance, "Bangladesh VAT on digital services: some services attract reduced rate", 27 May 2020 —
  <https://www.globalvatcompliance.com/globalvatnews/bangladesh-vat-on-digital-services-some-services-attract-reduced-rate/> (fetched; older)

**Australia**

* [AU-TAX-INVOICE] ATO, *Tax invoices* — <https://www.ato.gov.au/businesses-and-organisations/gst-excise-and-indirect-taxes/gst/tax-invoices> (extract; fetch blocked)
* [AU-REGISTER] ATO, *Registering for GST* — <https://www.ato.gov.au/businesses-and-organisations/gst-excise-and-indirect-taxes/gst/registering-for-gst> (extract; fetch blocked)
* [AU-S38-190] GST Act 1999 s.38-190 (AustLII) — <https://classic.austlii.edu.au/au/legis/cth/consol_act/antsasta1999402/s38.190.html> (fetch blocked)
* [AU-GSTR-2025-1] ATO, GSTR 2025/1 — <https://www.ato.gov.au/law/view/document?DocID=GST%2FGSTR20251%2FNAT%2FATO%2F00001&PiT=99991231235958> (extract)
* [AU-GSTR-2005-6] ATO, GSTR 2005/6 (withdrawn) — <https://www.austlii.edu.au/cgi-bin/sinodisp/au/other/rulings/ato/ATOGSTR/2005/GSTR20056.html> (extract)
* [AU-EM-2015] Treasury, Exposure draft explanatory material, *Tax Laws Amendment (GST Treatment of Cross-Border
  Transactions) Bill 2015* — <https://treasury.gov.au/sites/default/files/2019-03/C2015-051_Explanatory-Material.pdf> (fetched; §2.129–2.145)
* [AU-DIV84] ATO, *GST cross-border transactions between businesses* — <https://www.ato.gov.au/businesses-and-organisations/international-tax-for-business/gst-for-non-resident-businesses/gst-cross-border-transactions-between-businesses> (extract)
* [AU-ACCC-PRICE] ACCC, *Price displays* — <https://www.accc.gov.au/business/pricing/price-displays> (extract)
* [AU-GMTAX] GM Tax, "Do I charge GST to overseas clients?", 19 Nov 2025 — <https://gmtax.com.au/do-i-charge-gst-to-overseas-clients/> (fetched)
* [AU-KS-2025] Knowledge Shop, "July 2025 round up" — <https://www.knowledgeshop.com.au/blog/july-2025-round-up-gst-on-cross-border-transactions-cfc-disclosure-risks> (fetched)

**Other markets**

* [INTL-PWC] PwC Worldwide Tax Summaries, VAT/GST rates quick chart — <https://taxsummaries.pwc.com/quick-charts/value-added-tax-vat-rates> (extract)
* [IN-KPMG] KPMG, India GST Council recommendations, Sep 2025 — <https://kpmg.com/us/en/taxnewsflash/news/2025/09/india-recommendations-gst-council-meeting.html> (extract)
* [GB-THRESHOLD] GOV.UK, *VAT thresholds* — <https://www.gov.uk/how-vat-works/vat-thresholds> (extract)
* [PK-KPMG] KPMG Pakistan, *A Brief of Provincial Tax Laws 2026* — <https://assets.kpmg.com/content/dam/kpmgsites/pk/pdf/2026/07/A-Brief-of-Provincial-Tax-Laws-2026.pdf.coredownload.inline.pdf> (extract)

---

## 12. Change history

* 2026-12-02 — first version (tax research for the founders' request of 2026-12-02: country-locked tax per market).
  Companion `tax-regimes.proposed.json` schema 1.0.0. Not reviewed by an adviser.
