# Retail VAT and fiscal devices — question pack for owlERP POS (Bangladesh)

> Status: **Research, not reviewed by an adviser** · Owner: Founders (the Owletly team) with a Bangladeshi VAT adviser;
> research drafted by engineering (public beta track B8, AI-assisted) · Created 2026-12-25 · Sources accessed 2026-12-25 ·
> Counsel status: **not reviewed** (§7) · Next review: when an adviser or the NBR helpdesk answers §4, after the FY2027-28
> Finance Act (June 2027), and no later than 2027-06-30
> · Decisions: **D-1689** (no fiscal-device integration in the beta; POS offered to outlets outside the NBR's EFD
> categories; receipts carry the Mushak-6.3 fields), D-1680 (POS on Android, tablets and Chrome; offline replay), D-1679
> and D-587 (counter payments are record-only), D-1678 (risk acceptance instead of counsel until revenue)
> · Related: [ADR-0029](../../adr/0029-branches-branch-scoped-roles-and-pos.md), [ADR-0022](../../adr/0022-tax-per-market-country-locked.md),
> [`tax-per-market.md`](../tax-per-market.md) (Bangladesh VAT, Mushak-6.3 particulars, thresholds), modules
> [`pos`](../../architecture/modules/pos.md), [`stock`](../../architecture/modules/stock.md) (branches and their BIN),
> [`books`](../../architecture/modules/books.md), [`sales`](../../architecture/modules/sales.md), runbook [`pos.md`](../../runbooks/pos.md),
> [beta plan](../../product/beta-plan.md) B8 (and the alpha plan's B6, CF-04).

> [!WARNING]
> **Not legal or tax advice, and no legal conclusion.** Written by engineers and an AI assistant, none of whom is a lawyer
> or a tax adviser. It records what public sources said when we read them on 2026-12-25, how sure we are, what owlERP POS
> does today and what it would take to change. Every question in §4 is open. Nothing here says that an outlet must, or
> need not, install a fiscal device, nor that a receipt Owletly prints is, or is not, a valid tax invoice. A merchant's
> obligations are the merchant's; this pack exists so that an adviser can answer them for the product.

Contents: 0 How to read this · 1 Summary · 2 What the sources say · 3 What owlERP POS does meanwhile (D-1689) ·
4 Questions for the adviser · 5 If integration is confirmed: a fiscal-device adapter (8-10 days) · 6 Risks and limits of
this research · 7 Counsel status · 8 Sources · 9 Change history

---

## 0. How to read this

* **Confidence** on every finding, as in the folder [README](../README.md): **P** = read in a primary source (the Act's
  authentic English text, an NBR page); **S** = reputable secondary source (a national newspaper reporting an NBR order,
  an accounting firm); **W** = weak secondary or a search-result summary only; **C** = sources conflict. A `W` or `C`
  finding never drives a hard product block; it drives a default and a question.
* `[EFD-n]` tags point to §8. The general VAT findings (thresholds, Mushak-6.3 particulars, FY27 changes) are not repeated
  here: they are [`tax-per-market.md`](../tax-per-market.md) §3.2 and §3.4, cited as `[TPM §n]`.
* **Terms.** *EFD*: electronic fiscal device, a cash register that computes VAT, keeps the sales record and sends it to the
  NBR. *SDC*: sales data controller, a box that sits between an existing POS or software and the NBR and does the same for
  the sales the POS records. *EFDMS*: the NBR's Electronic Fiscal Device Management System, the server the devices report
  to. *IVAS*: the NBR's Integrated VAT Administration System (eVAT, online returns). *BIN*: business identification
  number (VAT registration). *Enlisted*: a turnover-tax person (below the registration threshold).

## 1. Summary

1. **The obligation comes from NBR orders, not the Act.** The VAT and Supplementary Duty Act 2012 (authentic English text,
   November 2025) does not name an electronic fiscal device or a sales data controller; it says every registered **or
   enlisted** person issues a tax invoice "in the manner prescribed by rules" (s.51) and keeps records for five years
   (s.107). The device obligation is reported as NBR general orders: 13 business types in city corporation areas in 2018
   (under the 1991 Act), the EFDMS order of August 2023 that handed installation to Genex Infosys, jewellery shops (2025)
   and hotels and restaurants on highways (2025). We hold none of these orders' primary text. **P / S**
2. **The categories cover most of retail.** The 2018 list reads: residential hotels, restaurants, fast food shops,
   sweetmeat shops, furniture stores, dress and boutique shops, beauty parlours, electronic and electrical appliance
   retailers, community centres, shopping malls, department stores, general stores and super shops, gold and silver
   traders, for outlets above the VAT-free ceiling. Whether that list still applies, and how it maps to a turnover
   threshold now that registration starts at Tk 50 lakh, is question Q1. **S** — this matters for D-1689: "outlets outside
   the NBR's EFD categories" may be a small market if the 2018 list stands (§6, R1).
3. **Installation is the NBR's contractor's job, and it has struggled.** Genex Infosys supplies, installs and maintains the
   devices at its own cost for a commission on the VAT collected (0.52 % to 0.538 %) under a 2023 contract for 300,000
   devices over five years; it had installed about 11,000 to 16,000 by mid-2024 and the NBR issued a show-cause letter and
   considered ending the programme. In 2025 the NBR still assigned jewellery shops and highway restaurants to Genex. **S**
4. **A merchant's own POS is meant to coexist, through an SDC.** The 2023 general order, as reported, says that where a
   business on the list "uses POS or own software", Genex sets up the interconnection between an SDC and that software
   with the software provider's help. No public interface specification was found. **S** (the order itself: not read)
5. **The NBR now ingests sales data from EFDs, POS machines or software** into its e-VAT risk engine (April 2026 report);
   no rule found says which software may connect or how. **W/S**
6. **owlERP POS today (D-1689):** no fiscal device; a branch with a BIN prints a receipt titled "VAT invoice
   (Mushak-6.3)" with the seller's name, address and BIN, the receipt number and time, each item's VAT rate and VAT, the VAT
   split by rate and the total; a branch without a BIN prints a cash memo. Since track B9 the sale keeps the seller block the
   till printed on the customer's receipt, so a reprint is the receipt the customer holds, even for a sale rung up offline
   before the branch's BIN reached the till (§3).
7. **If an adviser confirms that the beta's outlets need a device**, a fiscal-device adapter behind an integration port with
   a simulator is sized at **8-10 engineer-days** (§5). Nothing is built before the answer (D-1689).

## 2. What the sources say

### 2.1 The Act (primary)

| # | Finding | Source | Conf. |
|---|---|---|---|
| A1 | "Every registered or enlisted person, shall issue a tax invoice, in the manner prescribed by rules, on such date or before that date when tax becomes payable on the taxable supply." An enlisted (turnover-tax) person is inside s.51, not only a VAT-registered one. | [EFD-1] s.51 | P |
| A2 | Credit and debit notes carry the original invoice's serial, date and time; the recipient's name, address and BIN when the VAT effect exceeds Tk 5,000 (otherwise the note cannot support a decreasing adjustment). Relevant to a counter return. | [EFD-1] s.52 | P |
| A3 | Records, including tax invoices issued, are kept for **5 years** in the prescribed form and manner. | [EFD-1] s.107 | P |
| A4 | Turnover tax: 4 % of turnover for a person enlisted or required to be enlisted, with no input credit (s.63); thresholds: enlistment Tk 30 lakh, registration Tk 50 lakh since 9 January 2025. | [EFD-1] s.63; [TPM §3.2] | P |
| A5 | The text read contains no provision naming an electronic fiscal device, a sales data controller or an electronic cash register; the nearest is s.44 (vending machines and similar automatic devices). The device obligation must therefore rest on the Rules or on NBR orders. | [EFD-1] (searched) | P (absence in this text only) |

### 2.2 The NBR's orders and programme (secondary)

| # | Finding | Source | Conf. |
|---|---|---|---|
| B1 | NBR order of 9 August 2018 (under s.37 of the VAT Act 1991): 13 business types in city corporation areas install EFDs by 1 November 2018, in district towns by 1 December 2018; mandatory where annual turnover exceeds the VAT-free ceiling (then Tk 50 lakh). The device connects to the EFDMS through an API; the receipt shows the business's name, address, BIN, the VAT and an **NBR authorisation code**; the NBR can activate and deactivate the device remotely; the database is kept six years. | [EFD-2] | S |
| B2 | 22 August 2023: the NBR launched the EFDMS and contracted Genex Infosys to install 300,000 devices at retailers in Dhaka and Chattogram over five years (60,000 a year), free to the retailer, who earns a commission on VAT recorded through the device. | [EFD-3], [EFD-4] | S |
| B3 | The 2023 general order (as reported): field VAT officials survey businesses and hand the list to Genex; **a listed business that uses POS or its own software gets an SDC interconnected with that software**, set up by Genex with the software provider; a business with a broken device issues receipts by hand and enters the sales once repaired; Genex may report non-compliant businesses to the commissionerate. | [EFD-4] | S |
| B4 | 2024: about 11,000 of the 60,000 devices due in year one were installed; the SDC "could not be properly configured"; the NBR moved to issue a show-cause letter and considered abandoning the programme, its second failure after the 2009 ECR scheme. Another report gives 15,995 installed against 30,000. | [EFD-5], [EFD-6] | S / C (counts differ) |
| B5 | January 2025: the NBR plans about 20,000 EFDs in jewellery shops, Genex assigned. March 2025: EFD or SDC mandatory at hotels and restaurants on highways; transactions enter IVAS through Genex. | [EFD-7], [EFD-8] | S |
| B6 | April 2026: the NBR's e-VAT engine takes real-time sales data from "EFD, POS machines or software", online returns and customs data into an automated risk module. | [EFD-9] | W/S |
| B7 | The NBR keeps a list of **enlisted VAT software firms** (55 at the time read); large businesses (Tk 5 crore turnover and above, as reported in 2019) were to buy VAT software from enlisted suppliers. Whether software that only issues receipts and keeps the sales book must be enlisted is not stated. | [EFD-10], [EFD-11] | P (the list) / S (the rule) |
| B8 | FY27 (Finance Act 2026): an electronic Mushak-6.3 and electronic preservation are allowed; MFS notifications or statements are recognised as Mushak-6.3. | [TPM §3.4] | S |

## 3. What owlERP POS does meanwhile (D-1689)

What the beta builds and says until §4 is answered. Each line names the code that does it.

| Area | Behaviour | Where |
|---|---|---|
| Fiscal device | None. No EFD or SDC port, adapter, setting or flag exists; nothing is sent to the NBR. | — (D-1689) |
| Marketing | owlERP POS is offered to outlets **outside the NBR's EFD categories**; the copy promises no fiscal compliance. Sales and support do not tell a merchant on the EFD list that Owletly replaces their device. | billing catalogue copy (`TestCatalogCopyMatchesWhatShipped`), [pricing.md](../../product/pricing.md) |
| VAT invoice or cash memo | A branch with a BIN (`stock.branches.bin`) prints a receipt titled **"VAT invoice (Mushak-6.3)"** / "ভ্যাট চালানপত্র (মূসক-৬.৩)": seller (workspace name, branch, address, BIN, trade licence, phone), receipt number and time, each item with quantity, price, VAT rate and VAT, the VAT split by rate, discount, total, payments and change. Without a BIN: a **cash memo** with no VAT lines. | `pos/receipt.go`, `apps/console/src/pos/components/ReceiptView.tsx` |
| Seller as printed (B9) | The till prints its receipt before the server answers and sends the seller block it printed; the sale keeps it (`pos.sales.seller`, migration 0007): a reprint after the branch's BIN, name or address changed is the receipt the customer holds, and a sale rung up (online or offline) before the branch's BIN reached the till stays a cash memo. A printed block that is not the branch at recording is flagged `seller_differs` for the manager. A sale sent without a block keeps the branch at recording; sales recorded before track B9 read the branch at print time. | `pos/receipt.go` (`soldSeller`, `sellerNow`), `TestReceiptKeepsTheSellerTheTillPrinted`, `TestReceiptKeepsTheSellerItWasSoldUnder` |
| Numbering | One unbroken series **per register** (`<CODE>-000042`), never reset; not numbered per fiscal year. Offline, the till prints a **provisional number** `<CODE>-P<device>-00001`, which the sale keeps and the real receipt prints beside its own. | `pos/store.go` (`receiptNumber`), pos.md §12 |
| Buyer details | The customer's name (or "Walk-in customer") only; no buyer address or BIN field at the counter. | `pos/receipt.go` |
| Returns | A counter return is a sales return (books' credit note) referencing the sale; the till prints no separate Mushak-6.7. | pos.md §3, books |
| Records | Sales, lines, payments and receipts are kept with the books ledger; nothing deletes a posted sale. | data-model.md (`pos.*`), ADR-0008 |
| Payments | Record-only (D-587, D-1679): the TrxID or approval code is kept, nothing is initiated. | pos.md §3.1 |

The gaps this table shows (fiscal-year numbering, buyer details above Tk 25,000 [TPM §3.4], the provisional serial, a
credit note form at the counter, branch-level BIN) are **questions in §4, not defects**: the product builds to the
adviser-independent default (D-1678) and changes the default when an answer lands.

## 4. Questions for the adviser

Phrased for a Bangladeshi VAT adviser or the NBR helpdesk; each names what it decides in the product. Answers go into §7
and a decision-log row (beta plan B8, "a decision-log row recording the answer or the risk acceptance").

### 4.1 EFD / SDC obligations and thresholds

| Q | Question | Decides |
|---|---|---|
| Q1 | Which general order(s) currently define who must use an EFD or SDC, and what is the list of business types and areas today? Is the 2018 list of 13 types (B1) still in force under the 2012 Act, and does it apply nationwide or only to city corporation areas and the areas the NBR has surveyed? | Whether D-1689's "outlets outside the EFD categories" is a real market; the marketing copy |
| Q2 | Is the obligation triggered by a turnover threshold (registration at Tk 50 lakh? enlistment at Tk 30 lakh?), by the NBR's survey and notice to the business, or by both? Does an enlisted (turnover-tax) outlet ever need a device? | Which merchants the product warns; books' threshold monitor [TPM C-BD-8] |
| Q3 | Is the obligation per business or per outlet (each branch with its own device or SDC)? | Per-branch settings; how many devices a multi-branch merchant needs |
| Q4 | Is the device mandatory before the NBR or Genex installs one, or only once installed (i.e. may a listed outlet keep selling with its own POS until it is surveyed)? | Whether owlERP POS may be sold to a listed outlet at all before integration |
| Q5 | Is Genex Infosys still the NBR's sole contractor for EFD/SDC supply and installation in 2026-27, and is the 2023 contract in force after the 2024 show-cause? | Who Owletly would integrate with (§5) |

### 4.2 EFDMS / Genex integration or coexistence

| Q | Question | Decides |
|---|---|---|
| Q6 | For a listed business that uses its own POS software (B3), what exactly does the SDC do: fiscalise each sale before the receipt prints (returning a fiscal number, an NBR authorisation code or a QR), or only receive copies of sales afterwards? | Whether the till must wait for the device before printing (offline sales, D-1680) |
| Q7 | Is there a published interface for POS-to-SDC or POS-to-EFDMS (API documentation, message format, transport: USB, serial, LAN, cloud), and who issues credentials and test devices to a software vendor? | §5's adapter shape; whether a simulator can be built from a specification |
| Q8 | Must a POS software vendor be approved, certified or enlisted by the NBR (the enlisted VAT software list, B7) to connect, or to issue electronic Mushak-6.3 under FY27? Is enlistment needed for software that issues receipts and keeps the sales book only? | Whether Owletly applies for enlistment |
| Q9 | Can a cloud POS fiscalise server-side (Owletly's server to EFDMS) instead of through a device at the outlet, and does the NBR accept a browser till on a phone or tablet (D-1680) as the point of sale? | Server-side versus till-side adapter (§5) |
| Q10 | What happens to sales made while the device, the SDC or the network is down: hand receipts entered later (B3), or a provisional fiscal record? Is there a time limit? | The offline queue and `max_offline_hours` (72) |
| Q11 | Does a listed outlet with a working EFD still need to issue a separate Mushak-6.3, or is the EFD receipt the tax invoice? If both systems run, which receipt does the customer get? | Whether owlERP POS prints at all at an EFD outlet, or hands the sale to the device |
| Q12 | Are the commission on VAT recorded through the device (B2) and the shortened return (B3) available to a business whose sales reach the NBR through an SDC attached to its own POS? | Merchant-facing copy only |

### 4.3 The counter receipt below the BIN threshold

| Q | Question | Decides |
|---|---|---|
| Q13 | An **enlisted** (turnover-tax) person must "issue a tax invoice" (s.51, A1). Which form is that at the counter (Mushak-6.3, the form recorded as Mushak-6.9 at medium confidence in [TPM §3.2], or another), and what must it carry? Is it titled "tax invoice" even though it shows no VAT? | The receipt's title and fields for a branch with an enlistment number but no BIN; today it prints a cash memo |
| Q14 | Is a person below the enlistment threshold (under Tk 30 lakh) under any receipt obligation at the counter, and is "cash memo" the right title? | The cash memo's title |
| Q15 | The product stores the BIN on the **branch**. Under central registration, does every outlet print the one BIN of the business, and under unit (branch) registration its own? Is an enlistment number printed in the same place as a BIN? | Whether the BIN moves to the workspace with a per-branch override, and whether a separate enlistment field is needed |

### 4.4 What the receipt must carry

| Q | Question | Decides |
|---|---|---|
| Q16 | Rule 40's particulars as amended for FY27 [TPM U4, Q8]: which apply to a retail counter receipt to a consumer (the form reference and title, the signature, buyer details)? Does the buyer's name, address and BIN above Tk 25,000 apply at the counter, and only when the buyer asks for it? | Whether the till asks for a buyer BIN on large sales |
| Q17 | Must the serial be numbered **per fiscal year** (1 July to 30 June) for the whole business, or may each register keep one unbroken series that never resets (`<CODE>-000042`)? May two registers of one outlet run separate series? | Receipt numbering (a migration if per fiscal year) |
| Q18 | Is a receipt given **offline** under a provisional serial composed on the till (`<CODE>-P<device>-00001`) acceptable, with the server's number printed on a later reprint, or must the till hold a pre-allocated block of the real series? | The offline receipt (D-1680; pos.md §13) |
| Q19 | Is a thermal receipt of 58 or 80 mm an acceptable Mushak-6.3, and is an electronic copy (FY27, B8) acceptable if the customer asks for one by SMS or e-mail? | Print layout; an e-receipt feature |
| Q20 | On a counter return, must the till print a credit note (Mushak-6.7) naming the original receipt's serial, date and time (A2), or is the books credit note enough? | A printed credit note at the counter |
| Q21 | Does a reprint have to say "copy" or "duplicate", and may it show seller details different from the original if the branch's registration changed since? (owlERP POS reprints the seller as the till printed it, §3.) | The reprint's marking |
| Q22 | Does recording a bKash TrxID on the receipt, or the MFS notification recognised as Mushak-6.3 from FY27 (B8), change what the counter receipt must carry for a wallet payment? | Whether the wallet TrxID is printed |

## 5. If integration is confirmed: a fiscal-device adapter (8-10 days)

Built **only** if the adviser's answers make a device or SDC connection necessary for the outlets the beta serves (D-1689;
the beta plan's descope list). It follows ADR-0012: a port with a deterministic simulator first, the live adapter behind
it once the interface (Q7) and test credentials exist.

**Shape.** A new integration kind `fiscal` (`internal/integrations/fiscal`: `Provider` with `Fiscalise(ctx, Invoice)
(Fiscalised, error)`, `Status(ctx)`, `CloseDay(ctx, date)` and, if the SDC is fed after the sale, `Submit(ctx, batch)`),
registered in the hub with a simulator and one live adapter named after the confirmed interface (`efdms` for a server
route, `sdc` for a device at the outlet). pos owns the call: a register gains `fiscal_mode` (`off` | `shadow` | `required`)
and a sale stores its fiscal record (`pos.sales.fiscal`: device or SDC id, fiscal number, NBR authorisation code, QR
payload, signed time). The receipt prints the fiscal number and QR when present. Whether the call is made by the server
(core to EFDMS) or by the till (browser to a device on the LAN or USB, Q9) is the first decision; the estimate covers
either, not both.

| Step | Work | Days |
|---|---|---|
| 1 | Read the confirmed interface and order (Q6, Q7, Q10, Q11), write the port, its errors and an ADR amendment to ADR-0029 | 1 |
| 2 | `integrations/fiscal`: the `Provider` interface, the deterministic **simulator** (fiscal numbers, authorisation codes, a QR payload, refusals, a device that is down, a late batch) and hub wiring; adapter tests | 1.5 |
| 3 | pos: `fiscal_mode` per register (setting and migration), the fiscal record on the sale, fiscalising in the sale's transaction or right after it with retries (job), the `shadow` mode that records but never blocks | 2 |
| 4 | Offline and failure rules: a sale rung up while the device or network is down is queued for fiscalisation and printed as the answer to Q10 allows; the manager's view lists unfiscalised sales; returns and credit notes fiscalised the same way | 1.5 |
| 5 | Receipt and app: the fiscal number and QR on `ReceiptView` and the ESC/POS layout (58/80 mm), Bangla labels; for a till-side adapter, the browser transport (WebUSB or LAN) and its tests | 1.5 |
| 6 | Live adapter against the vendor's test device or sandbox, idempotency (a sale fiscalised once on retry or replay), signature or credential handling in `.env` (D-1676) | 1 |
| 7 | Docs and operations: pos.md, the runbook (setting a register's device, what to do when it is down), data model, event catalogue, security notes; ops visibility of devices | 0.5 to 1 |
| | **Total** | **8.5 to 9.5** (8-10 with review fixes) |

Not in the estimate: obtaining a test device or credentials from the NBR or Genex (an external gate), NBR or vendor
certification of Owletly's software (Q8), a hardware purchase, and any change to sales or books beyond storing the fiscal
reference.

## 6. Risks and limits of this research

| # | Risk or limit | Effect | What we do |
|---|---|---|---|
| R1 | The 2018 EFD categories (B1) name most retail formats owlERP POS is built for (clothing, department stores, super shops, electronics, restaurants, sweets) | "Offered to outlets outside the NBR's EFD categories" (D-1689) may leave a narrow market, and a merchant on the list may still buy POS | For the founders: Q1-Q4 first; until answered the copy promises no fiscal compliance and support tells a merchant that has an EFD or was surveyed to keep it |
| R2 | No primary text of any EFD general order was read (only press reports) | Categories, thresholds and dates may be out of date | Every finding in §2.2 is S at best; nothing in the code depends on it |
| R3 | The programme's status is unclear after 2024 (B4 versus B5) | An integration built for Genex's SDC may target a scheme that is replaced | Q5 before §5 starts |
| R4 | The Rules (VAT and SD Rules 2016, Rule 40 as amended for FY27) were not read in primary text | The receipt's particulars rest on [TPM §3.4] (medium) | Q16-Q21 |
| R5 | Branch-level BIN in the product versus central or unit registration | A multi-branch merchant may print a BIN that is not the outlet's | Q15; the merchant enters what their certificate says |
| R6 | Search extracts and newspaper reports give conflicting device counts | None for the product | Recorded as C |

## 7. Counsel status

| Date | Reviewer (firm, person) | Scope | Outcome | Sections updated |
|---|---|---|---|---|
| — | — | — | **Not yet reviewed.** No question in §4 is answered; D-1689 stands (no fiscal device in the beta). | — |

## 8. Sources

All accessed **2026-12-25**. "Fetched" = full text read; "extract" = seen through search results only.

* [EFD-1] The Value Added Tax and Supplementary Duty Act, 2012, Authentic English Text, S.R.O. 440-Law/2025/326-Mushak,
  Bangladesh Gazette Extraordinary, 13 Nov 2025 — <https://www.dpp.gov.bd/upload_file/gazettes/59282_45242.pdf> (fetched;
  ss.44, 51, 52, 63, 107 read; searched for "electronic", "device", "fiscal") — **P**
* [EFD-2] The Financial Express, "NBR makes EFD installation mandatory for businesses", 14 Aug 2018 (updated 16 Aug 2018) —
  <https://thefinancialexpress.com.bd/trade/nbr-makes-efd-installation-mandatory-for-businesses-1534219378> (fetched) — **S**
* [EFD-3] bdnews24.com, "NBR signs deal with Genex Infosys to install 300,000 devices at retailers to track sales, VAT",
  28 Aug 2023 — <https://bdnews24.com/business/az2gdgxn2m> (fetched) — **S**
* [EFD-4] The Financial Express, "VAT through EFD and SDC: NBR to offer commission for Genex", 29 Aug 2023 —
  <https://thefinancialexpress.com.bd/trade/vat-through-efd-and-sdc-nbr-to-offer-commission-for-genex> (fetched) — **S**
* [EFD-5] The Financial Express, "Retail VAT collection flops on EFD setback", 2024 (mirrored by VATupdate on 23 Aug 2024) —
  <https://thefinancialexpress.com.bd/economy/retail-vat-collection-flops-on-efd-setback> (fetched; the page shows no
  date, the mirror's is used) — **S**
* [EFD-6] VATupdate, "Retail VAT collection hindered by EFD installation failure: NBR's setback with Genex Infosys",
  23 Aug 2024 — <https://www.vatupdate.com/2024/08/23/retail-vat-collection-hindered-by-efd-installation-failure-nbrs-setback-with-genex-infosys> (extract; fetch refused) — **W**
* [EFD-7] The Daily Star, "NBR plans to install nearly 20,000 EFDs in jewellery shops", 20 Jan 2025 —
  <https://www.thedailystar.net/node/3804446> (fetched) — **S**
* [EFD-8] The Financial Express, "Installation of EFD/SDC mandatory at hotels, restaurants located on highways: NBR",
  3 Mar 2025 — <https://today.thefinancialexpress.com.bd/print/installation-of-efdsdc-mandatory-at-hotels-restaurants-located-on-highways-nbr-1740937651> (fetched) — **S**
* [EFD-9] DigiBangla Tech News, "E-VAT Engine: NBR integrates real-time sales data with automated risk analytics",
  2 Apr 2026 — <https://digibanglatech.news/172621> (fetched) — **W/S**
* [EFD-10] National Board of Revenue, "NBR Enlisted Software Firm" — <https://nbr.gov.bd/nbr-enlisted/eng> (fetched; a
  contact list, no order number or requirements) — **P** (the list only)
* [EFD-11] The Financial Express, "NBR nominates suppliers for firms to buy VAT software", 2019 —
  <https://thefinancialexpress.com.bd/trade/nbr-nominates-suppliers-for-firms-to-buy-vat-software-1549710832> (extract) — **W**
* [TPM] [`tax-per-market.md`](../tax-per-market.md) §3.2 (registration and enlistment thresholds, statuses), §3.4
  (Mushak-6.3 particulars, FY27 electronic invoices, MFS statements), §8 U4 and §9 Q8 — sources accessed 2026-12-02.

## 9. Change history

* 2026-12-25 — first version (public beta track B8): the question pack (Q1-Q22), what the beta does meanwhile under
  D-1689, the sized fiscal-device adapter plan. Not reviewed by an adviser.
