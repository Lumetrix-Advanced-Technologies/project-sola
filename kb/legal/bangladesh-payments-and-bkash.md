# Bangladesh — payments, bKash and the law that applies to Owletly

> **Naming note (2026-12-04).** Written before the product was named Owletly ([ADR-0023](../adr/0023-rebrand-to-owletly.md), D-661 to D-664). Names and identifiers in this record were updated mechanically by the full rename ([ADR-0024](../adr/0024-full-rename-to-owletly.md), D-738); nothing else was edited. Older product names such as "Owletly books" or "Owletly closer" map to owlERP, owlKEEPER and the rest (glossary).

> Status: **Research, not reviewed by counsel** · Owner: Founders (the Owletly team) with counsel · Drafted by engineering
> (legal/regulatory research role, AI-assisted) · Created 2026-12-02 · Sources accessed 2026-12-02 · Next review: before any
> Bangladesh rail goes live, after the FY2027-28 Finance Act (June 2027), and no later than 2027-06-01
> · Related: [ADR-0021](../adr/0021-payment-providers.md) (payment rails; counsel items 1–6), [ADR-0019](../adr/0019-country-packs.md)
> (country packs), [ADR-0007](../adr/0007-money-integer-minor-units.md), modules [`payments`](../architecture/modules/payments.md),
> [`billing`](../architecture/modules/billing.md), [`shield`](../architecture/modules/shield.md), [`checkout`](../architecture/modules/checkout.md),
> [`books`](../architecture/modules/books.md), [`sales`](../architecture/modules/sales.md), [runbook](../runbooks/payments.md),
> [fraud-scoring §11](../architecture/fraud-scoring.md) (advance fee).

> [!WARNING]
> **Not legal or tax advice. Verify with a Bangladeshi lawyer and a Bangladeshi tax adviser before relying on any of it.**
> This document was researched and written by engineers and an AI assistant, **none of whom is a lawyer**. It summarises
> public sources as we read them on 2026-12-02; several are secondary, some conflict, and Bangladeshi rules changed
> repeatedly in 2024–2026. Nothing here is a legal conclusion. Every rate, limit and deadline below is to be encoded as
> **country-locked, operator-editable configuration with its source and a `verified_by_advisor: false` flag** until counsel
> confirms it. Where we are unsure we say so (confidence codes in §0).

> [!NOTE]
> **Update 2026-12-03: the Bangladesh card contingency is built, dormant (founders' decisions D-585, D-586, D-587).** bKash and Nagad stay the Bangladesh rails; if either rejects Owletly, operators switch it off and two **switched-off-by-default** card paths can be turned on:
> **(Flow B)** shoppers pay Bangladeshi merchants by Visa / Mastercard through **SSLCommerz on the merchant's own store**, and **(Flow A)** a Bangladeshi merchant pays its Owletly subscription by Visa / Mastercard through **Stripe Billing on Lumetrix's account**.
> This **supersedes the constraint in §4.8 and row R22 below** ("the Stripe rail is never offered to a Bangladeshi workspace", D-508) **only while the Flow A switch is on**; with it off, nothing in this document's constraints has changed. Owletly's role is unchanged and binding (D-587): a dashboard for business owners that never takes, holds, routes or forwards a buyer's payment and takes no cut.
> **No finding here has been reviewed by counsel, and the contingency is not cleared for live money.** The code refuses to switch the Flow A path on in live mode until counsel's written clearance is recorded, and every live use also waits on the questions the contingency depends on: Q14 (Lumetrix's possible Bangladeshi obligation; decision report P1-16), §4.8 (Bangladesh Bank limits on a business paying a foreign SaaS by card and the VAT the buyer's bank may deduct), ADR-0022 gate G3 (the GST treatment of Lumetrix's invoices to Bangladeshi businesses), Q1, Q3, Q5 and Q16 (licensing, escrow and "marketplace" now that a card gateway is in the flow; P1-12, P1-19) and the new **Q19 to Q22 in §8 H**.
> What was built: [ADR-0021 v0.4 note](../adr/0021-payment-providers.md), [`integrations/sslcommerz.md`](../architecture/integrations/sslcommerz.md), [`integrations/stripe-bd-cardholders.md`](../architecture/integrations/stripe-bd-cardholders.md), [runbook §3.2, §3.3 and §10.5](../runbooks/payments.md).

Contents: 0 How to read this · 1 Executive summary · 2 Owletly's position · 3 bKash for merchants · 4 Laws and regulations ·
5 What shield's advance fee must respect · 6 Implications table · 7 Bangladesh tax configuration seed · 8 Questions for
counsel · 9 What changed recently (2024–2026) · 10 Limits of this research · 11 Counsel status · 12 Sources

---

## 0. How to read this

* **Confidence codes** on every finding: **P** = read in a primary source (gazette, statute on bdlaws, regulator
  instruction, bKash's own developer documentation or terms page); **S** = reputable secondary source (law or accounting
  firm briefing, national newspaper report of a circular); **W** = weak secondary or search-result summary only;
  **C** = sources conflict. `[P1]`-style tags point to §12.
* **"Constraint"** means what Owletly's product does about a finding: a setting default, a validation, UI copy, a runbook step,
  or **needs counsel** (nothing is enforced as law until confirmed; the default is the conservative reading).
* Bengali clause numbers are kept as published (e.g. Digital Commerce Operation Guidelines `৩.২.১০` = 3.2.10).
* Amounts are BDT; "lakh" = 100,000, "crore" = 10,000,000.

## 1. Executive summary

1. **Owletly stays outside payment-service licensing only as long as it never holds, routes or settles anyone else's money.**
   The Payment and Settlement Systems Act 2024 makes it an offence to operate a payment system or provide payment services
   without a Bangladesh Bank licence (s.4(2), s.37(1)), and in September 2026 Bangladesh Bank publicly named 22 unlicensed
   payment platforms [S6, S7]. ADR-0021's design (Flow B money goes straight into the **merchant's own** bKash account; Flow A
   money is **Owletly's own** subscription revenue into the patiHash bKash merchant account) is consistent with this, but
   whether a software platform that only *orchestrates* merchant-owned bKash accounts needs any authorisation is **a
   counsel question** (§8 Q1–Q3). Red lines regardless: no pooled collection for merchants, no Owletly wallet or store credit,
   no netting Owletly's fees out of shopper money.
2. **bKash does offer true auto-debit, but as separately enabled products.** The *Subscription Payment* product lets a
   merchant auto-debit a customer for a **fixed amount on a fixed cycle between a start and an end date**, with a pre-debit
   SMS, retries on an "agreed timeline", and customer cancellation [P2]. *Direct Charge* allows automatic deductions after
   a one-time wallet + OTP + PIN binding [P3]. Ordinary *Tokenized Checkout with agreement* is **not** auto-debit: every
   payment still needs the customer's PIN on a bKash page [P3, P5]. For Flow A, a per-cycle pay link remains the baseline;
   automatic renewals need bKash to enable Subscription Payment (or Direct Charge) on the patiHash account, and plan
   changes/proration do not fit a fixed-amount subscription.
3. **bKash's current API (v2) differs from the adapter we built (v1.2.0-beta):** v2 has **Auth & Capture** (hold then capture
   or void) [P6], refunds **within 60 days**, up to **10 partial refunds**, no duplicate refund within 10 minutes, and refunds
   are **paid from the merchant's current collection balance** (they fail with "Insufficient Balance" if it is empty) [P4].
   A webhook (IPN) exists [P7]. ADR-0021's `auth_capture = false` for bKash is out of date.
4. **Shield's advance fee is squarely inside the Digital Commerce Operation Guidelines 2021** (gazetted 4 July 2021) [P1]:
   advance payment only for goods **in Bangladesh and "ready to ship"**; for goods that **cannot be handed to a courier
   within 48 hours** of full payment, **no more than 10% of the product price** may be taken in advance unless through a
   **Bangladesh Bank-approved escrow** service (`৩.২.১০`); hand-over to the courier within 48 hours and delivery within
   **5 days (same city) / 10 days (other city or village)** once the full price is paid (`৩.৩.১–৩.৩.২`); if delivery fails,
   **full refund within 10 days through the same channel, fees borne by the seller** (`৩.৫.১`); force majeure: tell the buyer
   within 48 hours and **refund within the next 72 hours** (`৩.৪.৪`); complaints answered within **72 hours** (`৩.৪.২`).
   Bangladesh Bank's 2023 merchant-acquiring and escrow guideline reportedly adds a **3-day refund** on cancellation after a
   digital payment [S4]. §5 turns these into shield defaults.
5. **Consumer Rights Protection Act 2009, s.45:** failing to properly sell or supply a promised product or service against
   the price paid is punishable by up to 1 year's imprisonment, a fine up to Tk 50,000, or both [P8]. This is the merchant's
   exposure if an advance is taken and the order is neither delivered nor refunded; Owletly's defaults should make the
   compliant path the easy one.
6. **VAT: Bangladesh changed the rules twice in a year.** The Finance Ordinance 2025 moved "sale of goods online"
   (S099.60) from 5% to the 15% standard rate [S9]; the Finance Act 2026 (FY2026-27) then defined "electronic sales",
   let online retailers account at 7.5% (trade VAT) or 15%, taxed marketplaces at 15% on their commission only, moved VAT
   returns to quarterly (**reversed** by the VAT and SD (Amendment) Ordinance 2026, gazetted 14 Oct 2026: returns are
   **monthly** again, due 15 days after the period [S21]; detail in [tax-per-market.md](tax-per-market.md) §3.5), allowed **electronic Mushak 6.3** invoices from ERP systems and accepts **MFS (bKash)
   notifications/statements as Mushak 6.3**, and made a **BIN or VAT enlistment certificate mandatory to open an MFS
   merchant account** [P9, S10, S11]. The VAT treatment of **Owletly's own subscription** (a software service sold by patiHash
   to Bangladeshi businesses) is **not settled here**: 15% standard rate is the conservative default; a reduced ITES/software
   rate or the registered-startup VAT holiday to 2035 may apply (§8 Q9–Q11).
7. **Income tax:** the ITES income-tax exemption (to 30 June 2027) now requires **all income to be received through bank
   transfer** [S9, S11]. If patiHash relies on it, collecting subscriptions into a **bKash** merchant account may endanger the
   exemption (§8 Q12). Companies must keep records for **12 years** under the Income Tax Act as amended in 2026 [S10];
   digital-commerce records 6 years [P1]; VAT records 5 years [S9].
8. **Why Bangladeshi merchants pay patiHash by bKash, not Lumetrix by card (confirms ADR-0021):** a Bangladeshi business
   paying a foreign SaaS by card is limited by Bangladesh Bank's FE rules (individual online card payments capped at USD
   300 per transaction; annual business card quotas such as USD 40,000 for BASIS-member IT firms and USD 10,000 for e-CAB
   members) [W1]; imported services carry **15% VAT deducted by the remitting bank** and income-tax withholding on
   payments to non-residents [S10]; and a foreign platform with 100,000+ Bangladeshi subscribers is now a **digital
   permanent establishment** [S10, S11]. A draft Cross-Border Digital Trade Policy 2026 would also require foreign sellers to
   register a DBID [S15].
9. **Data protection is now real law:** the Personal Data Protection Ordinance 2025 (No. 61 of 2025, gazetted 6 Nov 2025),
   amended February 2026 (No. 23 of 2026), with a compliance window reported to end around May 2027 and a narrowed
   localisation duty (a synchronised copy in Bangladesh for restricted data) [S12, S13]. Its exact current status (reported
   as continued as an Act in April 2026) must be confirmed (§8 Q15).
10. **Revenue by holder account is a legal fact, not just a report:** money in the patiHash bKash account is patiHash's
    Bangladeshi revenue (Bangladeshi VAT and income tax); money in the Lumetrix Stripe account is Lumetrix's. Moving value
    between them is a cross-border payment with FE, withholding and VAT consequences. Reports must show revenue **per
    holder account and currency without netting**, and any consolidated "Owletly total" must be labelled a management view
    (§6 row R1, §8 Q13).

## 2. Owletly's position (facts from ADR-0021, not legal conclusions)

| | Flow A — merchant pays Owletly | Flow B — shopper pays merchant (checkout, shield advance fee) |
|---|---|---|
| Who receives the money in Bangladesh | **patiHash**, into the Owletly team's bKash merchant account | **the merchant**, into **its own** bKash merchant account (merchant of record) |
| Does Owletly hold or route the money? | It is Owletly's own revenue | **No.** Owletly creates the payment with the merchant's credentials and verifies the result; bKash settles to the merchant |
| What Owletly is, in payments terms (our reading) | a merchant collecting its own fees | a software provider orchestrating a licensed provider's API for the merchant |
| What would change the analysis | collecting for third parties into the team account; an Owletly wallet/credit balance | any pooled collection, payout to merchants, escrow run by Owletly, fees netted from shopper money (ADR-0021 option T3, rejected) |

## 3. bKash for merchants

### 3.1 Account types and onboarding

| Finding | Conf. | Source |
|---|---|---|
| bKash PGW merchant categories named in the developer FAQ: **Merchant Plus, Merchant Lite A, Merchant Lite B, Medium, Small, Micro, PRA** (Personal Retail Account); M2M/B2B features depend on category whitelisting | P | [P3] |
| Typical merchant wallet documents: NID/photo ID, photo, a SIM, **trade licence**, shop address and contacts; TIN and a bank-account declaration reported as "not mandatory"; bKash's online-business application asks for NID, trade licence, bank account and a website/app | W | [W2] |
| Traders without a trade licence can open a **Personal Retail Account (PRA)** with their NID on a number not previously used for bKash; PRA has lower limits | W | [W2], bKash PRA page (blocked by bot protection, not read) |
| **New (Finance Act 2026):** a **BIN or VAT enlistment certificate must be produced to open an MFS merchant account** (VAT and SD Act 2012 s.4(3)(ঘ) as inserted) | **P** | [P9] p.4 item 5 |
| Bangladesh Bank's *Guidelines for Merchant Acquiring and Escrow Services 2023* (PSD Circular 10, 26 Sep 2023; Bangla only) require acquirers (banks, MFS, PSPs, PSOs) to keep: name and addresses, NID, **TIN**, **Digital Business ID (DBID)**, up-to-date trade licence, incorporation certificate and BIN where applicable; merchants are risk-rated annually; online merchants with > Tk 10 lakh monthly volume are queried above **30%** month-on-month growth (marketplaces **25%**) | S | [S4, S5] |
| Digital Commerce Operation Guidelines: every digital-commerce operator must hold **at least one of** trade licence, VAT registration, TIN, UBID or PRA number **and display it** on its marketplace or social-media page (`৩.১.১২`) | P | [P1] |

### 3.2 bKash payment-gateway products (as documented on 2026-12-02)

| Product | What the customer does per payment | Fit for Owletly | Conf. |
|---|---|---|---|
| Checkout (URL based) | wallet number + OTP + PIN on a bKash-hosted page | one-off payments (Flow A pay link, Flow B) | P [P3] |
| Tokenized Checkout **without** agreement | wallet + OTP + PIN | one-off | P [P10] |
| Tokenized Checkout **with agreement** | one-time binding (wallet, T&C, 6-digit OTP) creates an `agreementId`; afterwards **PIN on a bKash page for every payment** (`bkashURL` redirect) | faster repeat payments; **not** auto-debit | P [P3, P5] |
| **Tokenized Auth & Capture** (with or without agreement) | wallet + OTP + PIN; amount is **reserved, not deducted**; merchant captures (full or lower amount, once) or voids; hold **expires automatically** after a limited window (length not published) | advance fee as a *hold* until dispatch; see §5 | P [P6] |
| **Direct Charge** | one-time binding with wallet + OTP + PIN; then "automatic deductions … without the need for repeated authorization", described as "ideal for recurring or subscription-based services"; customer can unlink from the bKash app ("Linked Apps"); unlink may take hours, merchant-confirmed | Flow A automatic renewals (needs bKash enablement and commercial terms) | P [P3] |
| **Subscription Payment** | customer enables a subscription with start date, end date, **fixed amount** and cycle; bKash auto-debits; see §3.3 | Flow A automatic renewals at a fixed plan price | P [P2] |
| Dynamic Charging | a service/convenience fee shown on the payment screen and **instantly distributed among designated beneficiaries** by bKash; PGW only | the only bKash-sanctioned way to split a shopper payment; not used by Owletly today (needs counsel and bKash) | P [P3] |
| B2B Payout / M2M payment | merchant-to-merchant transfers; category-restricted; fees on the sender; 60-day refund for M2M | a Bangladeshi merchant could pay its Owletly subscription **from its own merchant wallet** by M2M if both categories are whitelisted | P [P3] |
| Refund / Refund Status | — | §3.6 | P [P4] |
| Webhook (Instant Payment Notification) | — | payment events pushed to the merchant server; signature scheme not documented on the pages we read (a third-party client reports AWS-SNS-style signed messages [W3]) | P [P7] / W |

### 3.3 Recurring payments and subscriptions — the terms that bind Flow A

bKash's customer-facing *Subscription Payment – Terms & Conditions* [P2] (read in full 2026-12-02) say, in substance:

1. By enabling Subscription Payment the customer authorises bKash to make **auto payments to the merchant** "according to
   subscription details i.e. start date, end date, **fixed payment amount**, and payment cycle".
2. The customer receives a **pre-notification SMS before the payment date** (except daily subscriptions) and must keep
   enough balance.
3. Success and failure are notified by SMS; on failure **bKash retries "as per the agreed timeline between bKash and
   Merchant"**.
4. If the auto payment fails for insufficient balance or account status, **the merchant may discontinue the service**.
5. Cancellation is notified by SMS; the customer can re-subscribe any number of times; problems unsubscribing go to
   bKash support (16247).
6. The merchant receives no confidential information about the customer's bKash account.

**Constraints for `billing` (Flow A, Bangladesh):**

* The adapter capability `recurring` must distinguish **`pay_link_per_cycle`** (works with Checkout today),
  **`agreement_pin_each_cycle`** (Tokenized with agreement: still a customer action each cycle) and **`auto_debit_fixed`**
  (Subscription Payment / Direct Charge: needs bKash enablement on the patiHash account). Default `pay_link_per_cycle`.
* With `auto_debit_fixed`, a plan change, proration, coupon or VAT change means **cancelling and re-creating** the
  subscription at the new fixed amount; `billing` must never try to charge a different amount against an existing one.
* The retry schedule belongs to bKash ("agreed timeline"); Owletly's dunning must not add its own charge attempts on top, and
  must mirror bKash's success/failure, not guess. Suspension follows Owletly's policy ("merchant may discontinue the service")
  and the existing `tenant_suspended` path.
* UI copy at sign-up must state the fixed amount, cycle, start/end date, that bKash sends an SMS before each debit, and how
  to cancel (in Owletly and in the bKash app).

### 3.4 Limits

| Finding | Conf. | Source |
|---|---|---|
| Bangladesh Bank notification of 27 Mar 2025: personal MFS accounts may **send money** up to Tk 50,000/day and Tk 3,00,000/month, **cash in** Tk 50,000/day and Tk 3,00,000/month; **balance limit** raised from Tk 3,00,000 to Tk 5,00,000 | S | [S8] |
| Limits on **customer payments to merchants** (the limit that matters for PGW payments) are not stated in the sources we could read | — | gap: ask bKash (§8 Q6) |
| Merchant receiving is reported as unlimited; merchant cash-out/transfer limits apply (e.g. transfer to personal wallet Tk 50,000/day) | W | search summaries only |
| M2M limits are "configurable … category-wise … daily or monthly" | P | [P3] |
| Bangladesh Bank 2023 guideline growth monitoring (30% / 25% month-on-month for larger online merchants / marketplaces) | S | [S4] |

Constraint: `payments` and `billing` read per-provider amount limits from configuration (`bkash.max_payment_minor`,
`bkash.max_monthly_minor`, unset by default) and surface bKash's own limit errors verbatim rather than inventing limits.

### 3.5 Fees (MDR) and settlement

* bKash's PGW merchant fee is **not published** in any source we could read; secondary sources quote roughly 1.5–2% and
  negotiated per merchant [W4]. Bangla QR (the national QR scheme) had an MDR band of 1–1.15%, and in August 2026 Bangladesh
  Bank reportedly removed the floor [W4]; that is QR, not PGW. **Constraint:** fees are configuration per merchant account
  (`fee_bps`, `fee_fixed_minor`), never hard-coded; reconciliation uses the fee bKash reports, not the configured one.
* Settlement timing (T+0/T+1) is not documented on the pages we read. Under Bangladesh Bank's 2023 escrow guideline online
  merchants "may face up to two weeks delay" before receiving escrowed payments [S5]. **Constraint:** `payments` must not
  assume settlement before delivery; settlement is whatever bKash reports (`ListSettlements`).

### 3.6 Refunds, reversals and disputes

| Finding | Conf. | Source |
|---|---|---|
| Full or partial refunds; **up to 10 refunds per transaction**; total ≤ `maxRefundableAmount` (lower than the payment when a bKash coupon applied) | P | [P4] |
| **Refund window: within 60 days of the transaction date**; error `2071 Refund after %s days not allowed` | P | [P4], [P3] |
| Duplicate refund not allowed within 10 minutes | P | [P4] |
| **Refunds are paid from the merchant's current collection balance**; error `2023 Insufficient Balance` | P | [P4] |
| Auth & Capture: void releases a hold immediately; an uncaptured hold expires and is released automatically | P | [P6] |
| No card-style chargeback product is documented; customer disputes go to bKash customer care (16247) and, for consumer matters, to the Directorate of National Consumer Rights Protection (DNCRP) | W | [P2], [P8] |

Constraints: shield and `payments` must (a) block refund attempts past day 60 with a clear message and route the operator
to an off-platform refund procedure (runbook), (b) show "refund failed: bKash balance too low" as an actionable state, not a
generic failure, (c) keep the existing stable idempotency key and the 10-minute duplicate guard, (d) never deduct bKash or
Owletly fees from a shopper refund (Digital Commerce Guidelines `৩.৫.১`: charges are borne by the seller).

### 3.7 API, security and branding

* The current documentation is **v2** (`https://tokenized.sandbox.bka.sh/v2/tokenized-checkout/...`); Owletly's adapter targets
  v1.2.0-beta (ADR-0021). `paymentId` is valid for **24 hours** and can be executed **once**; calls time out at **30 s**;
  callback URLs carry a `signature` parameter; credentials are an app key + bearer token from Grant Token [P5]. Migration to
  v2 is an engineering gap (§6 R20), not a legal one.
* bKash's PGW merchant terms page and branding rules sit behind bot protection and **were not read** (§10). Logo use,
  button wording and placement must follow whatever the bKash merchant agreement says; ask the account manager (§8 Q7).

### 3.8 Platforms and aggregators collecting for others

* bKash PGW onboarding is per merchant (each merchant signs its own agreement and gets its own credentials) [P3, W2].
  Nothing we read lets a third party collect into its own account for other merchants except licensed aggregators.
* Under the PSS Act 2024 any person providing payment services needs a Bangladesh Bank licence (s.4(2)); Bangladesh Bank's
  28 Sep 2026 warning named 22 unlicensed "pay" platforms [S7].
* bKash's own split mechanism is *Dynamic Charging* (bKash distributes the fee among designated beneficiaries) [P3].
* **Constraint:** Owletly never asks a merchant to share its bKash password with Owletly staff, never uses one merchant's
  credentials for another merchant's orders, never collects Flow B money into the team account, and never offers payouts.
  Whether using merchant-owned API credentials on the merchant's behalf needs bKash's written consent (and whether the
  merchant agreement allows a technology partner to hold them) is §8 Q4–Q5.

## 4. Laws and regulations that bear on Owletly

### 4.1 Payment and Settlement Systems Act 2024 and payment licensing

| Finding | Conf. | Source |
|---|---|---|
| Parliament passed the Payment and Settlement Systems Bill on **2 July 2024**; it brings bank and non-bank payment services under a statute for the first time | S | [S6] |
| No person, institution or company may operate a payment system or provide payment services without a Bangladesh Bank licence (**s.4(2)**); breach is an offence (**s.37(1)**); reported penalties up to 5 years' imprisonment or Tk 50 lakh fine or both, and up to 3 years / Tk 30 lakh for false information and other contraventions; issuing or trading prepaid payment instruments needs approval | S | [S6, S7] |
| The Act is reported as in force since January 2025 and as the basis for new PSP licences in 2026; Bangladesh Bank published a **draft PSO Regulation 2025** (4 Nov 2025) to sit under it; the *Bangladesh Payment and Settlement System Regulations 2014* (PSO vs PSP distinction) remain the operating rulebook | W | search summaries; the draft PDF could not be retrieved (§10) |
| **28 Sep 2026:** Bangladesh Bank warned the public against 22 platforms "providing payment services and operating payment systems" without a licence, citing s.4(2) and s.37(1), and advised businesses not to use them | S | [S7] |
| Digital Commerce Guidelines: no digital wallet, gift card, cash voucher or other money substitute may be issued, used or traded without Bangladesh Bank permission (`৩.১.৯`); no money business may be run digitally without Bangladesh Bank permission (`৩.১.১০`); cashback may not be held in the platform's wallet (`৩.৫.৩`) | P | [P1] |

**Our reading (needs counsel):** a merchant collecting **its own** sales proceeds into **its own** licensed-provider account
is the ordinary merchant case; patiHash collecting Owletly's subscription into the team's bKash merchant account is the same.
A software platform that triggers payments on merchant-owned accounts and never holds funds is designed to be a technology
provider, not a PSP, but the Act's definition of "payment service" and any technical-service-provider carve-out were not
available to us. **Constraint:** keep the red lines in §2 as product invariants (no pooled collection, no payouts, no
stored value, no fee netting) and get a written opinion before any feature that touches them (§8 Q1–Q3).

### 4.2 Mobile financial services

* *Bangladesh Mobile Financial Services Regulations 2022* and Bangladesh Bank's trust-fund guidelines govern bKash as an MFS
  provider [S16]. Customer limits as revised on 27 Mar 2025 are in §3.4 [S8]. These bind bKash and its customers; for Owletly
  they matter as **limits that may decline a payment** (surface the provider's error) and as the reason bKash, not Owletly,
  holds customer funds.

### 4.3 Digital Commerce Operation Guidelines 2021 (Ministry of Commerce)

Issued under the National Digital Commerce Policy 2020 (as amended), published in the **Bangladesh Gazette Extraordinary of
4 July 2021** (pp. 11245–11252), applying to the whole of Bangladesh with immediate effect (`১.১.২–১.১.৩`) [P1]. Read in the
original Bengali on 2026-12-02. The clauses that matter for Owletly's merchants (paraphrased in English; the Bengali text
governs):

| Clause | Rule (paraphrase) | Who it binds | Owletly module |
|---|---|---|---|
| `৩.১.২` | Product/service details and terms (return, change, delivery time) shown clearly | seller / marketplace | checkout, closer |
| `৩.১.৬` | Tell the buyer in advance about special software or cookies on the site | seller | checkout |
| `৩.১.৭` | Personal data: say what is collected, where stored, how used; take **prior consent** (checkbox allowed) | seller | checkout, crm |
| `৩.১.৯–৩.১.১০` | No wallets/vouchers/money substitutes or money business without Bangladesh Bank permission | everyone | payments, billing |
| `৩.১.১২` | Hold at least one of trade licence, VAT registration, TIN, UBID, PRA; **display it** on the page | seller | checkout (store footer) |
| `৩.১.১৪` | Keep all transaction information **at least 6 years**; give it to authorities on demand | operator | books, sales, ops retention |
| `৩.১.১৫` | Marketplace pays third-party sellers within **10 days** after the buyer receives the goods, net of commission/delivery | marketplace | not applicable (Owletly is not a marketplace) |
| `৩.১.১৭` | Terms on sales, refunds, returns, delivery method and time **written in Bangla** and displayed | seller / marketplace | checkout, shield landing page |
| `৩.১.১৯` | Never demand more than the advertised price | seller | checkout, shield |
| `৩.২.৯` | Show stock; "out of stock" items: **no payment** except as in 3.2.10 | seller | checkout, stock |
| **`৩.২.১০`** | **Advance price only for goods in the country and "ready to ship"; for goods not in a position to be handed to a courier within 48 hours of full payment, no more than 10% of the product price in advance; up to 100% through a Bangladesh Bank-approved escrow service** | seller | **shield, checkout** |
| `৩.৩.১` | After full payment, hand the goods to the courier **within 48 hours** and inform the buyer (phone, email or SMS) | seller | shield (dispatch SLA), closer |
| `৩.৩.২` | Once the full price is paid: deliver within **5 days** (same city) or **10 days** (other city or village) of the order | seller | shield, sales |
| `৩.৩.৪` | No separate delivery charge per item within one order unless delivered separately and disclosed | seller | checkout |
| `৩.৩.৭` | Give a printed bill showing VAT and income tax (if any) | seller | books, sales (Mushak 6.3, §4.7) |
| `৩.৪.১` | Complaint channel published; a **compliance officer** to liaise with DNCRP | operator | closer, settings |
| `৩.৪.২` | Record complaints and resolve within **72 hours**, informing the buyer | operator | closer |
| `৩.৪.৪` | Force majeure after full payment: tell the buyer **within 48 hours of the order**, refund in full **within the next 72 hours**; no pressure to buy something else | seller | shield, sales |
| `৩.৪.৫–৩.৪.৬` | Sanctions: cancellation of trade licence, company or VAT registration; complaints to DNCRP and courts | — | — |
| **`৩.৫.১`** | **If an advance was paid (any method incl. mobile financial service) and delivery fails on time, refund the full amount within at most 10 days (excluding the payment channel's processing time) through the same channel; any charge is borne by the marketplace/seller; inform the buyer; never more than paid; the deadline may be relaxed if the buyer failed to take delivery** | seller | **shield, payments, sales** |
| `৩.৫.২` | Cashback applied within 72 hours of payment | seller | — |
| `৩.৫.৩` (second) | Bangladesh Bank-approved escrow service **may** be used | — | §4.4 |

Notes on status and uncertainty:

* **48 vs 72 hours (C):** several news and secondary sources describe the 10%-advance rule with **72 hours** [S2, S17]; the
  gazetted text we read says **48 hours** [P1]. We found no gazetted amendment; some reports mention a later (2021)
  amendment. **Default to 48 hours** (stricter) and ask counsel (§8 Q8).
* **Binding force (S):** a law-firm briefing notes most rules are written as binding but the guidelines are not an Act;
  enforcement is through the sanctions in `৩.৪.৫` and the Consumer Rights Protection Act [S1].
* **Partial advances (needs counsel):** the 48-hour hand-over and 5/10-day delivery duties are triggered by **full**
  payment; the 10% cap and the 10-day refund rule apply to **any** advance. Whether a delivery-charge-sized advance on a
  cash-on-delivery order (shield's default) is an "advance of the product price" is not addressed (§8 Q8).
* **DBID / UBID:** the Ministry of Commerce introduced **Digital Business Identification (DBID)** registration in 2022, with
  the number to be displayed on the business's site or page [S18]; the Bangladesh Bank 2023 guideline lists DBID among
  merchant onboarding documents [S4].
* A draft **Digital Commerce Act / Digital Commerce Authority Act** (2023) and a **Cross-Border Digital Trade Policy 2026**
  draft (public comment to 6 Aug 2026) exist; neither is in force as far as we could find [S15, S19].

### 4.4 Bangladesh Bank escrow and merchant-acquiring rules

| Finding | Conf. | Source |
|---|---|---|
| **30 Jun 2021:** Bangladesh Bank instructed banks, MFS and PSPs (from 1 Jul 2021) to hold e-commerce advance payments and release them to the merchant only after delivery confirmation (merchant submits delivered-order lists); direct customer payments into e-commerce accounts stopped | S | [S3] |
| **26 Sep 2023, PSD Circular 10 — *Guidelines for Merchant Acquiring and Escrow Services 2023*** (Bangla only): applies to banks, MFS, PSPs and PSOs as acquirers; escrow mandatory, customer payments held in **trust-cum-settlement accounts** and released after delivery; no escrow charge to customers; merchants may wait up to two weeks; **refund within at most 3 days if the customer cancels after a digital payment**; merchant KYC and risk rating; licences of non-compliant PSOs/PSPs/MFS can be suspended | S | [S4, S5] |
| An escrow implementation committee with FBCCI and e-CAB was formed (Oct 2023) | S | [S20] |
| Which bKash merchant categories and products are under escrow, whether escrow is applied automatically on the PGW, and whether a shield advance fee (a partial advance on a COD order) is in scope — **not stated in any source we could read** | — | §8 Q5 |

Constraint: Owletly **does not and must not** run escrow itself (that is a licensed activity). If bKash applies escrow to a
merchant's PGW collections, `payments` must treat money as **not settled until bKash reports settlement**, and shield
needs a way to pass delivery confirmation to whatever the escrow provider requires (gap, §6 R9).

### 4.5 Consumer Rights Protection Act 2009 (Act 26 of 2009)

* **s.45**, punishment for not properly selling or supplying promised goods or services: "any person who does not properly
  sell or supply the promised goods or service in exchange for the price paid" — imprisonment up to **1 year**, or a fine up
  to **Tk 50,000**, or both [P8] (read in Bengali on bdlaws).
* **s.44**, punishment for deceiving buyers by false advertisement [P8] (title read; text not quoted here).
* **s.76**, any consumer may file a written complaint with the Director General of DNCRP, who investigates; a successful
  complainant receives part of the fine [P8].
* The Digital Commerce Guidelines point aggrieved buyers to DNCRP and the courts (`৩.৪.৬`) [P1].

Constraint: shield's advance-fee defaults (§5) keep merchants on the compliant path (deliver or refund on time), and the
shopper-facing pages state the merchant's identity, refund policy and complaint channel in Bangla.

### 4.6 VAT and Supplementary Duty Act 2012 (as amended by Finance Ordinance 2025 and Finance Act 2026)

| Finding | Conf. | Source |
|---|---|---|
| Standard VAT rate **15%**; reduced/specific rates by service code | S | [S11] |
| Finance Ordinance 2025: **S099.60 "Sale of goods online" withdrawn from the reduced list → 15%** (was 5%) | S | [S9] |
| Finance Act 2026: transactions initiated online are "**electronic sales**" irrespective of payment/delivery mode; **online retail may account at 7.5% (trade VAT) or 15%** without Mushak 4.3; **online marketplaces pay 15% on their commission/fee only**; online advertising becomes service code S007.20 at **5%** and joins the mandatory VDS list | S | [S10, S11] |
| Finance Act 2026 made VAT returns quarterly [S10, S11]; **reversed** by the *VAT and SD (Amendment) Ordinance 2026* (gazetted 14 Oct 2026): returns are **monthly** again, due within **15 days** of the end of each tax period (20 days for government bodies, banks, insurers); July–September 2026 returns extended to 25 Oct 2026. Whether the same ordinance changed other Finance Act 2026 VAT provisions (e-Mushak 6.3, MFS statements, BIN for MFS merchant accounts) is not reported | S / C | [S21] |
| Finance Act 2026 / NBR instruction 11 Jun 2026: **Mushak 6.3 may be issued and kept electronically (ERP)**; **for mobile financial services, the online notification or statement counts as Mushak 6.3** (Rule 40 amended); ERP records are legally admissible (s.107(2ka)) | **P** | [P9] items 10, 16; [S10, S11] |
| NBR instruction: **BIN or enlistment certificate mandatory to open an MFS merchant account** (s.4(3)(ঘ)) | **P** | [P9] |
| Turnover enlistment (Tk 30–50 lakh) becomes automatic via eVAT; full registration above **Tk 50 lakh** | S | [S10] |
| Imported services: 15% VAT, the remitting **bank deducts it at source**; the challan serves as Mushak 6.3 | S | [S10] |
| VDS (VAT deducted at source) certificate **Mushak 6.6** within 3 working days of filing the return; no VDS where the invoice is issued from PKI/POS with buyer BIN (2025) | S | [S9] |
| **Registered startups** (as defined in the Income Tax Act 2023) exempt from VAT on local sales until **30 Jun 2035** (SRO 147/2026), customers must not deduct VDS, conditional on ERP/NBR-approved records; no input credit | S | [S10] |
| VAT on software/ITES supplied locally: sources disagree (15% "software production and distribution" vs a 5% reduced rate for ITES and local software) | **C** | [W5] vs [S10/S11 silent] |

The detailed, rate-by-rate VAT analysis (tax codes, Mushak-6.3 content, VDS on Owletly's own subscription when the customer is
a limited company, the startup and ITES routes) is in the sibling [`tax-per-market.md`](tax-per-market.md) and its
machine-readable [`tax-regimes.proposed.json`](tax-regimes.proposed.json); this section only records what bears on payments.

Constraints (feed the country-locked tax work, §7): Bangladesh tax rules live only in the `BD` country pack; a BD workspace
can never select another country's tax regime and vice versa; rates are operator-editable with `source`, `as_of` and
`verified_by_advisor`; Mushak 6.3 fields (seller name/BIN/address, buyer name/BIN where known, date and time, description,
quantity, value, VAT, SD) are produced by `books`/`sales` for VAT-registered merchants; a bKash payment notification is
**not** a substitute for the merchant's own sales invoice unless the merchant's adviser says so (the MFS rule is aimed at
MFS services; §8 Q10).

### 4.7 Income Tax Act 2023 (as amended 2025 and 2026)

| Finding | Conf. | Source |
|---|---|---|
| E-commerce platforms with annual turnover above Tk 1 crore are "specified persons" and must deduct tax at source on payments to suppliers (s.89, TDS Rules 2024 rule 3) and file withholding returns (s.177) | S | [S9, S10] |
| Income tax withholding on payments to non-residents (TDS Rules rule 5), e.g. technical services 10%, digital marketing 10% from FY2026-27 | S | [S10] |
| **Digital permanent establishment:** a non-resident's digital or online activity is a PE in Bangladesh where it has **100,000 or more Bangladeshi digital customers/subscribers** (s.2(92)); income is sourced in Bangladesh where a buyer orders through an online platform (s.27) | S | [S10, S11] |
| **ITES exemption** for listed IT-enabled services (incl. software as a service, software development) to **30 Jun 2027**, conditional (since 2025) on **all income being received through bank transfer** | S | [S9, S11], [W6] |
| Record retention: **companies 12 years**, others 6 years (s.72Ka, Finance Act 2026) | S | [S10] |

### 4.8 Foreign exchange — why Bangladeshi merchants are billed by patiHash in BDT (supports ADR-0021)

* Foreign Exchange Regulation Act 1947 and Bangladesh Bank FE circulars: international-card online payments by
  individuals for legitimate goods and services (software, e-books, subscriptions) up to **USD 300 per transaction**, from
  the travel quota plus up to USD 1,000 a year; business quotas include **USD 40,000/year for BASIS-member IT firms** and
  **USD 10,000/year for e-CAB members**, with banks checking applicable taxes (latest circular reported as FEPD-1 Circular
  40, 30 Sep 2026) [W1]. The circular PDFs could not be read (§10).
* On top of FE limits, a Bangladeshi business paying a foreign SaaS faces **15% VAT on imported services deducted by its
  bank** and possibly **income-tax withholding on the payment to a non-resident** [S10].
* Conversely, Lumetrix (Australia) billing Bangladeshi merchants directly could create Bangladeshi tax exposure for
  Lumetrix (digital PE at 100,000 subscribers; DBID registration for foreign sellers under the draft 2026 policy) [S10, S15].
* **Constraint (already ADR-0021):** a `BD` workspace is always billed on the bKash rail in BDT by patiHash; the Stripe rail
  is never offered to a `BD` workspace. *(2026-12-03: unchanged **while `billing.bd_card_contingency` is off**, its default. When an operator turns it on, a Bangladeshi workspace may move its whole subscription to the Lumetrix / Stripe card rail in USD; live use waits on Q14, this section's limits and Q19. See the note at the top.)* Any transfer of value between patiHash and Lumetrix is out of product scope and a
  counsel/finance item (§8 Q13).

### 4.9 Data protection and cyber security

| Finding | Conf. | Source |
|---|---|---|
| **Personal Data Protection Ordinance 2025** (Ordinance No. 61 of 2025) gazetted 6 Nov 2025 (promulgated 9 Oct 2025 per some reports): consent before collection, storage, transfer or use; citizens as owners of their data; a National Data Governance Ordinance 2025 creates the authority | S | [S12] |
| **Personal Data Protection (Amendment) Ordinance 2026** (No. 23 of 2026), 5 Feb 2026: broad localisation largely removed; at least one synchronised real-time copy in Bangladesh for restricted personal data and critical information infrastructure; jail terms for tech firms dropped | S | [S13] |
| Compliance window reported as **18 months from gazette → about May 2027**; reported to have been continued as an Act in April 2026 | W | search summaries |
| **Cyber Security Ordinance 2025** (No. 25 of 2025) in force 21 May 2025, repealing the Cyber Security Act 2023 | S | [S14] |

Constraint: consent capture on checkout/advance-fee pages (`৩.১.৭`), phone pseudonymisation (ADR-0010) and the PDPO
programme already on the roadmap; whether bKash `payerReference`/wallet numbers and `agreementId`s are "restricted" data
needing an in-country copy is §8 Q15.

### 4.10 Records and e-invoicing — the retention numbers side by side

| Rule | Period | Conf. |
|---|---|---|
| Digital Commerce Guidelines `৩.১.১৪` (all transaction information) | ≥ 6 years | P [P1] |
| VAT records, VDS certificate copies | 5 years | S [S9, S10] |
| Income Tax Act s.72Ka (companies / others) | 12 / 6 years | S [S10] |

Constraint: Owletly's default retention for a BD workspace's financial documents and payment records is **12 years**
(the longest applicable), configurable only upward by tenants and downward only by an operator with a recorded reason;
electronic Mushak 6.3 and ERP storage are permitted [P9]. EFD/SDC (electronic fiscal device) obligations for retail POS
were not researched (gap, §10).

## 5. What shield's advance fee must respect (Bangladesh)

The shield advance fee (fraud-scoring §10–§11; defaults `advance_fee_mode = delivery_charge` at ৳120, or `percent` at 10%,
`advance_fee_cap_minor = 0` "country pack may set one", `advance_fee_ttl_hours = 24`, `dispatch_sla_hours = 48`, refunds
operator-initiated only) is an **advance payment on a digital-commerce order** in the sense of the Digital Commerce
Operation Guidelines 2021 [P1] and, when paid by bKash, a digital payment under Bangladesh Bank's 2023 merchant-acquiring and
escrow guideline [S4, S5]. Moving it onto the new `payments` integration (ADR-0021 step 4) must keep or add the following.
They apply **only to workspaces whose country pack is `BD`** (country-locked); other packs get their own rules later.
Every number is configuration with `source` and `verified_by_advisor: false`.

| # | Rule shield must respect | Basis | Proposed BD default / validation | Conf. |
|---|---|---|---|---|
| A1 | **Money goes to the merchant's own bKash merchant account; Owletly never holds, pools or redistributes it.** Escrow, if any, is the provider's (Bangladesh Bank-approved), never Owletly's | PSS Act s.4(2) [S6, S7]; `৩.২.১০`, `৩.৫.৩` [P1] | invariant: shield requests the payment through `contracts.Payments` with the tenant's own credentials; no Owletly-owned collection account exists for Flow B | S/P |
| A2 | **Advance only for goods in Bangladesh and "ready to ship"**; no payment at all for items shown out of stock (except via escrow) | `৩.২.৯`, `৩.২.১০` [P1] | the advance request carries `ready_to_ship` (from `stock` availability when known, else the merchant's attestation in settings `advance_fee_goods_ready_to_ship`, default **true** for in-stock social-commerce merchants, editable); an order with any out-of-stock line goes to `manual_review`, not to an advance link | P |
| A3 | **10% cap when goods cannot be handed to a courier within 48 hours** of full payment, unless the provider is a Bangladesh Bank-approved escrow | `৩.২.১০` [P1] (48 h per the gazette; 72 h in some reports: **C**) | BD pack: `advance_fee_cap_percent_not_ready = 10` of the **goods value excluding delivery charge**; applied when `ready_to_ship = false` and the provider account is not flagged `escrow_approved` (operator-only flag, default false); `handover_hours_threshold = 48` | P/C |
| A4 | Never more than the advertised price or the order total | `৩.১.১৯` [P1] | existing total cap kept; validation rejects `amount_minor` overrides above the order total | P |
| A5 | **Hand the parcel to the courier within 48 hours** of (full) payment and tell the buyer | `৩.৩.১` [P1] | BD pack: `dispatch_sla_hours` maximum **48** (validation rejects higher in BD; lower allowed); the existing `shield.dispatch_sla.breached` alert stays; a closer message "handed to courier" on `shield.parcel.booked` (on by default in BD) | P (partial-advance trigger: needs counsel) |
| A6 | **Deliver within 5 days (same city) / 10 days (other city or village)** of the order once the full price is paid | `৩.৩.২` [P1] | new alert `delivery_deadline_days_same_city = 5`, `delivery_deadline_days_other = 10`, using the district shield already resolves for the buyer and the merchant's pickup district; alert, not a block (a partial advance may not trigger the rule: §8 Q8) | P |
| A7 | **Seller failed to deliver on time, or the order is cancelled by the seller: full refund of the advance, through the same channel, within at most 10 days; refund fees borne by the seller; never more than paid** | `৩.৫.১` [P1] | on cancel/return-to-merchant of an advance-paid order shield sets `refund_due_at` and emits `shield.advance_fee.refund_due`; BD `advance_refund_due_days` default **3** (stricter Bangladesh Bank 2023 rule [S4]), validation **1–10**; refund always the **full paid amount** to the **original bKash transaction** (no fee deduction, no store credit, no other channel); overdue → `shield.advance_fee.refund_overdue` + pulse/ops alert | P / S |
| A8 | **Force majeure after full payment:** inform the buyer within 48 hours of the order; refund within the next 72 hours | `৩.৪.৪` [P1] | merchant cancellation reason `force_majeure`/`out_of_stock` sets `refund_due_at = now + 72h` and sends the buyer a message; no "buy something else instead" prompt | P |
| A9 | **Customer cancels after a digital payment: refund within 3 days** | Bangladesh Bank PSD Circular 10/2023 as reported [S4] | same `advance_refund_due_days = 3` | S |
| A10 | Refund mechanics on bKash: within **60 days** of payment, ≤ 10 partial refunds, no repeat within 10 minutes, paid from the merchant's **current collection balance** | [P4] | refund button disabled after day 60 with a runbook link; "insufficient bKash balance" surfaced as its own state with retry; stable idempotency key kept | P |
| A11 | **Late, duplicate or unallocated payments are refunded**, never kept | `৩.৫.১`, `৩.১.১৯` [P1] | unallocated advances get `refund_due_at` like A7; ops list of overdue unallocated refunds | P |
| A12 | **Buyer refuses a conforming delivery (the case the advance fee exists for):** whether the merchant may keep the advance (delivery charge) is **not addressed** by the Guidelines; `৩.৫.১` only relaxes the refund deadline when the buyer fails to take delivery | `৩.৫.১` [P1] | **needs counsel (§8 Q8d)**. Until then: the advance page must say **before payment, in Bangla**, whether and why the advance is kept on refusal; shield never keeps more than the disclosed delivery/return cost; books posts a kept advance only on an explicit merchant action | P / needs counsel |
| A13 | **Disclosures in Bangla before payment** on the public advance page and in the advance message: merchant name and identity number (trade licence / TIN / UBID / DBID / PRA), amount and what it covers, that it is deducted from the amount due on delivery, expected delivery time (5/10 days), refund policy and deadline, complaint channel, data-consent notice | `৩.১.২`, `৩.১.৭`, `৩.১.১২`, `৩.১.১৭`, `৩.৪.১` [P1] | BD pack: `advance_message` must contain `{amount}`, `{order}`, `{link}` and the page renders a fixed Bangla disclosure block (merchant cannot remove it); missing merchant identity number → warning in settings | P |
| A14 | **Complaints resolved within 72 hours** | `৩.৪.২` [P1] | a buyer reply about an advance opens a closer conversation tagged `advance_complaint` with a 72 h SLA | P |
| A15 | **Escrow interaction:** if the merchant's bKash collections are escrowed, the merchant is paid only after delivery confirmation | [S3, S4, S5] | shield marks the advance **paid** on verified payment (unchanged) but `payments` does not mark it **settled** until bKash reports settlement; shield exposes delivered-order evidence (tracking, `shield.parcel.delivered`) for the escrow provider (format unknown: §8 Q5) | S |
| A16 | **Hold instead of charge (optional, bKash v2 Auth & Capture):** authorise at the advance, capture at hand-over to the courier, void on cancellation (instant release, no refund needed) | [P6] | adapter capability `auth_capture = true` for bKash v2; shield setting `advance_fee_capture_on = payment \| dispatch` default `payment` until the hold-expiry window is known and counsel confirms a hold is not an "advance" (§8 Q6, Q8g) | P / needs counsel |
| A17 | **No Owletly-side automatic cancellation to keep money** and no pressure to switch products | D-046; `৩.১.১১`, `৩.৪.৪` [P1] | unchanged: `advance_fee_expired_action` default `manual_review` | P |
| A18 | **Records ≥ 12 years** (attempts, payments, refunds, messages, disclosures shown) | `৩.১.১৪` [P1]; ITA s.72Ka [S10] | BD retention default 12 years for `shield.advance_payments`, `shield.wallet_payments` and the payment attempts in `payments` | P / S |
| A19 | **Books:** an advance is a customer advance (liability), not revenue, until delivery; a refund reverses it; a kept advance becomes income only by explicit merchant action | D-051; accounting (not law) | unchanged posting; VAT on a kept delivery charge is a counsel item (§8 Q9) | — |

**Short answer to "what must the advance fee respect":** in Bangladesh, take it only for in-country, ready-to-ship goods (otherwise at
most 10% of the goods value unless through approved escrow); hand the parcel to the courier within 48 hours and deliver within
5/10 days; if the seller cancels or fails, refund the **full** advance through the **same bKash transaction** within 3 days
(at the latest 10, 72 hours for force majeure) at the seller's cost; disclose all of this in Bangla before payment; answer
complaints in 72 hours; keep records 12 years; and never let Owletly hold the money. Whether the merchant may keep the advance when
the buyer refuses delivery is the one open point that decides the product's value, and it is the first question for counsel.

## 6. Implications table (finding → Owletly product constraint)

Type: **D** setting default · **V** validation · **U** UI copy · **R** runbook / KB · **N** needs counsel (conservative default
until answered) · **E** engineering gap.

| # | Finding | Constraint | Type | Modules | Conf. | Counsel |
|---|---|---|---|---|---|---|
| R1 | Each settlement account belongs to a legal entity (bKash → patiHash; Stripe → Lumetrix) | Platform revenue shown **per holder account × currency**, never netted; a reporting-currency total labelled "management view (not statutory)", with FX source and date; entity names shown only to operators and on tax invoices | U, N | billing, ops | — | Q13 |
| R2 | Bangladesh tax law applies to BD supplies only | Tax regime **locked to `platform.tenants.country`** via the country pack; a BD workspace cannot select or be assigned another pack's tax codes, and vice versa; only operators edit rates, within the pack | V | countrypack, books, sales, billing | P/S | — |
| R3 | Rates and rules change yearly (2025, 2026) | Every BD rate/limit/deadline is config with `source`, `as_of`, `verified_by_advisor` (§7); UI shows "not verified by an adviser" until set | D, U | countrypack, books, billing, ops | — | — |
| R4 | VAT on Owletly's own subscription is unsettled (15% standard vs reduced ITES/software vs startup holiday) | Default **15%** on BD subscription invoices, issued by patiHash as Mushak 6.3 with patiHash's BIN; rate editable by operators only; an invoice paid net of VAT withheld at source (Mushak-6.6) counts as settled (see [`tax-per-market.md`](tax-per-market.md)) | D, N | billing | C | Q9–Q11 |
| R5 | bKash: agreement payments need a PIN each time; Subscription Payment / Direct Charge auto-debit exist [P2, P3] | Adapter `recurring` tri-state `pay_link_per_cycle` (default) / `agreement_pin_each_cycle` / `auto_debit_fixed` | D, E | payments (bkash adapter), billing | P | Q6 |
| R6 | Subscription Payment is a **fixed amount** on a fixed cycle [P2] | Plan change, proration, coupon or VAT change on an auto-debit subscription = cancel and re-create; never charge a different amount | V | billing | P | — |
| R7 | Customer gets a pre-debit SMS; may cancel; merchant may discontinue on failure [P2] | Sign-up copy states amount, cycle, start/end, SMS notice, how to cancel; Owletly runs no extra charge attempts beyond bKash's retries; suspension through `tenant_suspended` only | U, V | billing | P | — |
| R8 | bKash refunds: 60 days, 10 partials, 10-min duplicate, from collection balance [P4] | Validation and explicit error states (see A10) | V, U | payments, shield, sales | P | — |
| R9 | Bangladesh Bank escrow for e-commerce advances [S3–S5] | Never "settled" before provider settlement; delivery evidence available for escrow; Owletly never escrows | V, E, N | payments, shield | S | Q5 |
| R10 | MDR not published [W4] | Fees per merchant account in config; reconcile to provider-reported fees | D | payments, billing, books | W | Q6 |
| R11 | Customer/merchant limits set by Bangladesh Bank and bKash [S8] | Provider limit errors surfaced verbatim; optional config caps | U | payments, billing | S | Q6 |
| R12 | BIN/enlistment now mandatory for an MFS merchant account [P9]; trade licence or PRA; TIN; DBID [S4] | BD merchant bKash-onboarding checklist in the runbook; settings fields for trade licence / TIN / BIN / DBID / UBID / PRA; storefront and advance page **display** one of them (`৩.১.১২`) | R, U, V | payments, checkout, shield, ops | P/S | Q18 |
| R13 | T&C on sales, refunds, returns, delivery in **Bangla** (`৩.১.১৭`) | BD checkout and advance pages render Bangla terms (merchant-editable text, non-removable mandatory block) | U | checkout, shield | P | — |
| R14 | Consent before collecting personal data; tell buyers about cookies (`৩.১.৬–৩.১.৭`); PDPO 2025 | Consent checkbox and notice on BD checkout and advance pages; record consent with the order | U, V | checkout, crm, shield | P/S | Q15 |
| R15 | Complaint channel, compliance officer, **72-hour** resolution (`৩.৪.১–৩.৪.২`) | Merchant settings: complaint phone/email and compliance-officer name (shown on pages); closer SLA 72 h for complaint-tagged conversations | D, U | closer, settings, checkout | P | — |
| R16 | Retention: 6 (DCOG) / 5 (VAT) / 12 years (ITA companies) | BD default retention **12 years** for financial and payment records | D | books, sales, payments, shield, billing, ops | P/S | Q17 |
| R17 | Mushak 6.3 may be electronic; MFS statements count as 6.3 for MFS; printed bill with VAT (`৩.৩.৭`) | `books`/`sales` issue Mushak 6.3-compliant invoices for VAT-registered BD merchants; a bKash notification is not treated as the merchant's invoice | E, N | books, sales | P | Q10 |
| R18 | No wallets, vouchers, money substitutes without Bangladesh Bank approval (`৩.১.৯`); cashback not held in platform wallet (`৩.৫.৩`) | No Owletly wallet/store credit in BD; refunds only to the original channel; gift-card/voucher features disabled for BD | V | payments, sales, checkout | P | Q3 |
| R19 | PSS Act s.4(2) licensing; 22 unlicensed platforms named [S7] | Invariants: no pooled collection, no payouts to merchants, no stored value, no netting Owletly fees from shopper money; architecture review before any change | V, N | payments, billing | S | Q1–Q3 |
| R20 | bKash API is now v2 with Auth & Capture, Direct Charge, webhook IPN [P3, P5–P7] | Migrate adapter to v2; set `auth_capture = true`; verify webhook signatures if bKash documents a scheme, else keep pull-to-verify (D-057) | E | integrations/payment (bkash), payments, shield | P | Q6 |
| R21 | Merchant credentials used by Owletly on the merchant's behalf | Confirm bKash permits it (partner/aggregator agreement?); merchant terms authorise Owletly as technology provider | N, R | payments, shield | — | Q4 |
| R22 | FE limits, imported-services VAT, digital PE for foreign platforms [W1, S10] | BD workspaces always billed in BDT by patiHash on bKash; Stripe rail never offered to BD (already in country pack); block sign-ups that would put a BD-registered business on the Lumetrix rail. **Since 2026-12-03 the one exception is the dormant card contingency** (`billing.bd_card_contingency`, default off; `BillingProvidersGated = [stripe]` for `BD`; live use refused until counsel's clearance is recorded): the subscription moves to the Lumetrix rail only under that switch | V | countrypack, billing, ops | S/W | Q14, Q19, Q20 |
| R23 | ITES income-tax exemption needs income received through **bank transfer** [S9, S11] | Finance runbook: sweep bKash collections to patiHash's bank account promptly; consider offering bank transfer for BD subscriptions | R, N | billing (ops) | S | Q12 |
| R24 | PDPO 2025/2026: consent, possible in-country copy for restricted data | Wallet numbers, `payerReference`, `agreementId` treated as personal data: pseudonymised (ADR-0010) or encrypted, minimal retention beyond the 12-year financial record | V, N | payments, shield, billing | S | Q15 |
| R25 | Digital Commerce Guidelines advance-payment rules | Shield rules **A1–A19** (§5) | D, V, U | shield, payments, checkout, sales, books | P | Q5, Q8 |
| R26 | Prepaid checkout orders are advances too (`৩.২.১০`, `৩.৫.১`) | Checkout prepaid (full) orders in BD get the same ready-to-ship, 48 h hand-over, 5/10-day delivery and refund-due clocks as A2–A11 | D, V | checkout, sales, payments | P | Q8 |
| R27 | E-commerce platforms > Tk 1 crore turnover deduct TDS on supplier payments [S9, S10] | Later `books` feature: TDS on vendor bills for BD merchants above the threshold (gap) | E | books | S | — |
| R28 | Delivery charge per item only if delivered separately and disclosed (`৩.৩.৪`) | BD checkout charges one delivery fee per order unless split shipments are disclosed | V | checkout | P | — |
| R29 | Owletly as platform: possibly seen as a "marketplace" or liable under CRPA | Merchant terms make the merchant the seller of record; pages name the merchant, not Owletly, as seller | U, N | checkout, shield, legal | — | Q16 |

## 7. Bangladesh tax configuration seed (for the country-locked tax work)

A proposal for the `BD` pack's tax data, **not advice and not the schema** (the tax-per-market implementation owns the
schema; where [`tax-regimes.proposed.json`](tax-regimes.proposed.json) differs, the JSON is the seed of record and this list
is the payments-side cross-check). Each entry is locked to `country: BD`, operator-editable, and ships with `verified_by_advisor: false`.

```yaml
country: BD                      # locked: only workspaces with platform.tenants.country = BD may use these
regime: bd_vat_sd_2012           # VAT and Supplementary Duty Act 2012 as amended by Finance Act 2026
currency: BDT
as_of: 2026-12-02
verified_by_advisor: false
entries:
  - key: vat.standard_rate
    value_bps: 1500              # 15%
    source: "[S11] KPMG/RRH Bangladesh Tax 2026; [S9] ACNABIN Finance Ordinance 2025"
  - key: vat.online_goods_sale_rate          # S099.60 withdrawn from reduced list in 2025
    value_bps: 1500
    alt_value_bps: 750           # Finance Act 2026: online retail may account at 7.5% trade VAT
    source: "[S9]; [S10] Tuhin & Partners Finance Act 2026"
    note: "Merchant's own adviser decides which basis applies to the merchant."
  - key: vat.marketplace_commission_rate
    value_bps: 1500
    applies_to: "commission/fee only"
    source: "[S10]"
  - key: vat.owletly_subscription_rate          # Flow A, patiHash -> BD business
    value_bps: 1500
    source: "conservative default; [W5] conflicting reports of 5% for ITES/local software"
    note: "OPEN: counsel Q9 (service code, rate), Q11 (startup VAT holiday SRO 147/2026 to 2035-06-30)."
  - key: vat.return_frequency
    value: monthly               # due within 15 days of the period's end (FA 2026 quarterly rule reversed 14 Oct 2026)
    due_days_after_period: 15
    source: "[S21] Daily Star 16 Oct 2026 (VAT and SD (Amendment) Ordinance 2026); superseded: [S10], [S11]"
  - key: invoice.form
    value: "Mushak-6.3"
    electronic_allowed: true     # ERP-issued and stored electronically
    mfs_statement_counts_as_6_3: true   # for mobile financial services (Rule 40 amended)
    source: "[P9] NBR VAT instruction 2026-27 items 10, 16"
  - key: vds.certificate_form
    value: "Mushak-6.6"
    issue_within_working_days_of_return: 3
    source: "[S9]"
  - key: registration.enlistment_threshold_minor
    value: 300000000             # Tk 30 lakh
    source: "[S10]"
  - key: registration.vat_threshold_minor
    value: 500000000             # Tk 50 lakh
    source: "[S10]"
  - key: imported_services.vat_rate
    value_bps: 1500
    collected_by: remitting_bank
    source: "[S10]"
  - key: records.retention_years
    value: 12                    # max of ITA s.72Ka (companies 12), DCOG 3.1.14 (6), VAT (5)
    source: "[S10]; [P1]; [S9]"
  - key: merchant_mfs_account.requires_bin_or_enlistment
    value: true
    source: "[P9] VAT Act s.4(3)(gha) as inserted 2026"
```

## 8. Questions for counsel (and for bKash)

Precise enough to hand over as written. Each names what we will do until it is answered.

**A. Payment-services licensing (Payment and Settlement Systems Act 2024)**

* **Q1.** Under the PSS Act 2024 (definitions and s.4(2)), does a software provider that (a) stores a merchant's own bKash
  PGW API credentials, (b) creates, queries, captures, voids and refunds payments on the merchant's own bKash merchant
  account, and (c) never receives, holds or settles funds, need any Bangladesh Bank licence, registration or no-objection?
  Does the draft PSO Regulation 2025, or any "technical service provider" category, apply to it? Does the answer differ for
  a Bangladeshi company (patiHash) versus a foreign one? *Until answered: invariants R19.*
* **Q2.** Does patiHash collecting Owletly's **own** subscription fees from Bangladeshi businesses into its own bKash merchant
  account raise any PSS Act or MFS-regulation issue, including when collected by Subscription Payment or Direct Charge
  auto-debit, and when the fee has usage-based parts?
* **Q3.** Which of these would cross into payment services or stored value: (a) showing a merchant a consolidated "money
  received" view across its providers; (b) Owletly initiating refunds on the merchant's account at the merchant's instruction;
  (c) collecting a per-transaction Owletly platform fee through bKash Dynamic Charging; (d) netting Owletly's fee from a
  merchant's settlement; (e) store credit or vouchers in a merchant's checkout?
* **Q4.** (With bKash.) Does the standard bKash PGW merchant agreement allow a merchant to give its API credentials to a
  technology partner such as Owletly, and does bKash require a partner, integrator or aggregator agreement with Owletly?
* **Q5.** Under Bangladesh Bank PSD Circular 10 (26 Sep 2023, *Guidelines for Merchant Acquiring and Escrow Services 2023*):
  which merchants and payments must go through escrow; does it cover bKash PGW merchants generally, social-commerce
  merchants, in-stock goods, and **partial advances on cash-on-delivery orders**; how is delivery confirmed to the escrow
  provider; what are the exact text, trigger and clock of the reported **3-day** refund rule; and who bears it (acquirer or
  merchant)?

**B. bKash commercial and technical terms (ask the bKash account manager)**

* **Q6.** For patiHash's merchant category and for typical Owletly merchants: per-payment and monthly **customer-to-merchant
  limits** on the PGW; **eligibility, fees and rules for Subscription Payment and Direct Charge** (merchant categories, maximum
  amount, permitted cycles, whether the amount can vary, the retry "agreed timeline", the merchant's notification and
  cancellation duties); **Auth & Capture hold-expiry window**; **settlement timing** and whether escrow applies to our
  merchants; **MDR** per category; the **webhook signature scheme**; v1.2.0-beta deprecation date.
* **Q7.** bKash branding rules (logo, button text, placement) and any mandatory customer-facing wording for checkout,
  agreement creation and subscriptions.

**C. Digital Commerce Operation Guidelines 2021 and the shield advance fee**

* **Q8.** (a) Is a small advance equal to the delivery charge, taken on a cash-on-delivery order to deter refusals, an
  "advance of the product price" under `৩.২.১০`? (b) Is the hand-over threshold in `৩.২.১০` 48 hours (gazette of 4 July 2021)
  or 72 hours (as widely reported) — was the clause amended, and where is the amendment gazetted? (c) Do the 48-hour hand-over
  (`৩.৩.১`) and 5/10-day delivery (`৩.৩.২`) duties apply when only a partial advance is paid? (d) **May the merchant keep the
  advance when the buyer refuses a conforming delivery, if that is disclosed in Bangla before payment, and up to what amount
  (the actual return cost)?** (e) Does the 10-day refund in `৩.৫.১` run from the missed delivery deadline or from the
  cancellation, and does Bangladesh Bank's 3-day rule displace it? (f) Are the Guidelines enforceable against a merchant
  selling through its own Facebook page and an Owletly-hosted checkout, and against Owletly? (g) Is a **pre-authorisation hold**
  (bKash Auth & Capture, captured at dispatch) an "advance payment" for these rules?

**D. VAT**

* **Q9.** The correct service code and VAT rate for Owletly's subscription supplied by patiHash to Bangladeshi businesses
  (software / SaaS / ITES / other), whether prices to businesses must be shown VAT-inclusive, whether VDS applies when the
  customer is a withholding entity, and the VAT treatment of an advance kept by a merchant on a refused delivery.
* **Q10.** Can patiHash's Mushak 6.3 be issued electronically from Owletly's billing system (and on what conditions: NBR-approved
  software?); does the 2026 Rule 40 change (MFS notification/statement as Mushak 6.3) cover patiHash's own supplies paid by
  bKash, or only MFS providers' own services; and is it usable by Owletly's merchants for their bKash-paid sales?
* **Q11.** Is patiHash a "registered startup" eligible for the VAT holiday to 30 Jun 2035 (SRO 147/2026), and what records
  must be kept to keep it?

**E. Income tax**

* **Q12.** For the ITES exemption (to 30 Jun 2027): does income collected into a bKash merchant account and then transferred
  to patiHash's bank account satisfy "received through bank transfer"? If not, should Bangladeshi subscriptions be paid by
  bank transfer instead, or does patiHash forgo the exemption?

**F. Cross-border: the two settlement accounts**

* **Q13.** How may Owletly's revenue be attributed, shared and reported between patiHash (bKash, Bangladesh) and Lumetrix
  (Stripe, Australia): transfer pricing, Bangladesh Bank approval for outward remittances, withholding on payments to
  non-residents, VAT on imported services, the Australian side; which entity issues the tax invoice on each rail; and what
  a consolidated "Owletly total" may be called in management reports (ADR-0021 counsel items 1–2).
* **Q14.** Does Lumetrix acquire any Bangladeshi obligation (digital PE at 100,000 subscribers; DBID under the draft
  Cross-Border Digital Trade Policy 2026) if Bangladeshi businesses subscribe on the Stripe rail with overseas cards? Should
  the product refuse a Bangladeshi-registered business on that rail?

**G. Data, consumers and records**

* **Q15.** The current status of the Personal Data Protection Ordinance 2025 (No. 61 of 2025) as amended by Ordinance No. 23
  of 2026 (is it now an Act; the operative dates); whether bKash wallet numbers, `payerReference`, `agreementId` and shoppers'
  phone numbers processed by Owletly for merchants are "restricted" data needing an in-country synchronised copy; Owletly's role
  (custodian/processor) and the cross-border transfer conditions for Owletly's hosting.
* **Q16.** Can Owletly, hosting a merchant's checkout and advance-fee page, be treated as a "marketplace" under the Guidelines or
  be liable under CRPA 2009 s.44/45 for a merchant's failure to deliver or refund? What must Owletly's merchant terms and page
  footers say?
* **Q17.** Confirm the retention periods for patiHash and for merchants (12 years ITA s.72Ka vs 6 years DCOG vs 5 years VAT)
  and how to reconcile them with PDPO data minimisation.
* **Q18.** Must patiHash itself hold a DBID (and display it), and must merchants display theirs on Owletly-hosted pages?

**H. The Bangladesh card contingency (added 2026-12-03; built dormant, D-585 / D-586)**

Precise enough to hand over. They add to Q1, Q3, Q5, Q13, Q14 and Q16; they do not replace them. Each names what the product does until it is answered.

* **Q19.** (Flow A, card) May a Bangladeshi **business** pay a foreign company (Lumetrix, Australia) for a SaaS subscription by an **international Visa or Mastercard**? Which Bangladesh Bank limit, quota (for example the BASIS or e-CAB business quotas reported in §4.8) or authorisation applies per transaction and per year, does the card-issuing bank deduct the 15 % VAT on imported services or any income-tax withholding at source, and what must the customer or Lumetrix record?
  *Until answered:* the card path is off by default and, in live mode, cannot be switched on without the recorded clearance setting; the notice tells the owner the card must be enabled for international online payments and that the bank's own charges and limits apply; **no limit or tax is encoded**.
* **Q20.** (Flow A, tax) For Lumetrix's invoice to a Bangladeshi business on the card rail: is Australian GST-free export treatment correct, which evidence must Lumetrix keep (the product requires a declared business, its BIN and no Australian establishment, or an operator review; otherwise the purchase is **held**, never taxed with GST10), and does the Bangladeshi recipient's reverse-charge or withholding obligation require anything on Lumetrix's invoice? Does Lumetrix register or report anything in Bangladesh (Q14)?
  *Until answered:* strict export evidence or a held purchase; every contingency invoice's tax snapshot carries the warning that the treatment awaits counsel and an adviser (ADR-0022 G3).
* **Q21.** (Flow B, card gateway) Do the answers to Q1, Q3, Q5 and Q16 change when the provider is a **licensed card and wallet gateway** (SSLCommerz, reported as a payment service operator, not verified here) used by the merchant under its **own** Merchant Enrollment Form, with Owletly storing the merchant's store credentials, creating sessions, validating and refunding on the merchant's instruction and never receiving funds?
  Does the escrow regime of PSD Circular 10 apply to card payments for social-commerce merchants through such a gateway, and who bears the reported 3-day refund rule? Is the merchant's chargeback liability under the MEF consistent with Owletly never being the merchant of record (ADR-0021 counsel item 6)?
  *Until answered:* invariants R19; Owletly never holds or routes buyer money and takes no fee; shopper pages say "You pay the shop directly on SSLCommerz's secure page"; the merchant, not Owletly, contracts with SSLCommerz.
* **Q22.** (Flow B, wallets through the gateway) SSLCommerz also carries bKash and Nagad as channels. If bKash or Nagad **reject Owletly's direct integration**, may a merchant still accept those wallets through its own SSLCommerz store on Owletly-hosted pages (the `channels: auto` default shows wallets once Owletly's direct bKash and Nagad are both off), or would that contradict bKash's or Nagad's position or the merchant's agreements with them? (Ask bKash, Nagad and SSLCommerz.)
  *Until answered:* the merchant chooses `cards` only, `all` or `auto` for its store; the contingency is off by default and switched on only after a rejection.

## 9. What changed recently (2024–2026)

| Date | Change | Effect on Owletly | Conf. |
|---|---|---|---|
| 26 Sep 2023 (context) | Bangladesh Bank PSD Circular 10: *Guidelines for Merchant Acquiring and Escrow Services 2023* (escrow, 3-day refund, merchant KYC, growth monitoring) | §4.4, A9, A15 | S |
| 2 Jul 2024 | Payment and Settlement Systems Act 2024 passed (reported in force January 2025) | §4.1, R19 | S |
| 27 Mar 2025 | MFS limits raised (send money / cash in Tk 50k/day, Tk 3 lakh/month; balance Tk 5 lakh) | §3.4 | S |
| 21 May 2025 | Cyber Security Ordinance 2025 replaces Cyber Security Act 2023 | §4.9 | S |
| Jun–Jul 2025 | Finance Ordinance 2025: online sale of goods VAT 5% → 15%; ITES income-tax exemption needs income received through bank transfer; VAT records in ERP; new VDS guidelines (SRO 182/2025) | §4.6, §4.7, R23 | S |
| 9 Oct / 6 Nov 2025 | Personal Data Protection Ordinance 2025 promulgated / gazetted | §4.9, R24 | S |
| 4 Nov 2025 | Bangladesh Bank draft PSO Regulation 2025 published | §4.1 | W |
| 5 Feb 2026 | PDP (Amendment) Ordinance 2026: localisation narrowed | §4.9 | S |
| Apr 2026 | Data-protection ordinance reported continued as an Act | §4.9, Q15 | W |
| 11 Jun 2026 → Jul 2026 | FY2026-27 budget, NBR VAT instruction, Finance Act 2026: electronic sales; online retail 7.5%/15%; marketplaces 15% on commission; **quarterly VAT returns** (reversed 14 Oct 2026); **electronic Mushak 6.3** and **MFS statements as 6.3**; **BIN/enlistment mandatory for MFS merchant accounts**; startup VAT holiday to 2035; digital PE at 100,000 subscribers; online-platform income source rule; 12-year company records | §4.6–§4.7, §7, R4, R12, R16, R17 | P/S |
| 22 Jul – 6 Aug 2026 | Draft Cross-Border Digital Trade Policy 2026 consultation (DBID for foreign sellers, cross-border escrow) | §4.8, Q14 | S |
| Aug 2026 | Bangla QR MDR floor removed (QR, not PGW) | §3.5 | W |
| 28 Sep 2026 | Bangladesh Bank names 22 unlicensed payment platforms (PSS Act s.4(2), s.37(1)) | §4.1, R19 | S |
| 30 Sep 2026 | FE circular on international card limits (reported) | §4.8 | W |
| 14 Oct 2026 | *VAT and SD (Amendment) Ordinance 2026*: **monthly VAT returns restored** (15 days), reversing the Finance Act 2026 quarterly cycle | §4.6, §7 | S |
| ≈ Sep–Oct 2026 | bKash developer documentation v2: Tokenized Auth & Capture, Direct Charge, 60-day refund window, refunds from collection balance, webhook IPN | §3, R20, A10, A16 | P |

## 10. Limits of this research

* **Not a lawyer.** English paraphrases of Bengali texts are ours; the Bengali text governs.
* **bkash.com is behind bot protection.** Only the *Subscription Payment – Terms & Conditions* page loaded (2026-12-02); the
  PGW merchant terms (`/en/page/terms-of-use-checkout`), the tokenized-checkout terms, the PRA page and Auto Pay pages
  returned a "security verification" challenge, which we did not attempt to bypass. bKash's developer portal
  (developer.bka.sh) was read directly.
* **Bangladesh Bank PDFs** (FEPD circulars of 2025–2026, the draft PSO Regulation 2025) returned an HTML page instead of the
  document to automated fetches; PSD Circular 10/2023 is published in Bangla only. Findings on them are from reputable
  secondary sources (S) or search summaries (W).
* **The PSS Act 2024 text** was not read; licensing findings rely on press reports of the Act and of Bangladesh Bank's notice.
* **VAT on software/ITES** is reported inconsistently; we did not find the Third Schedule entry. Not resolved.
* Not researched: EFD/SDC (electronic fiscal device) obligations; Nagad (shield still offers it; its own terms and status
  need a separate check); Bangla QR acceptance; the Australian and other-country side.
* Research date 2026-12-02. Bangladesh revises VAT and income tax every June and Bangladesh Bank issues payment circulars
  frequently; anything here may be stale after the next Finance Act.

## 11. Counsel status

| Date | Reviewer (firm, person) | Scope | Outcome | Sections updated |
|---|---|---|---|---|
| — | — | — | **Not yet reviewed.** No finding here is verified by an adviser. | — |

## 12. Sources

All accessed **2026-12-02**. P = primary, S = reputable secondary, W = weak secondary / search summary.

**Primary**

* **[P1]** Ministry of Commerce, *ডিজিটাল কমার্স পরিচালনা নির্দেশিকা ২০২১* (Digital Commerce Operation Guidelines 2021), Bangladesh
  Gazette Extraordinary, 4 July 2021, pp. 11245–11252. Notice page:
  https://mincom.gov.bd/site/notices/371031ac-1c83-40b4-9db0-8a9c03f6b2e7/ ; PDF:
  https://objectstorage.ap-dcc-gazipur-1.oraclecloud15.com/n/axvjbnqprylg/b/V2Ministry/o/office-mincom/2024/12/13ad70feb24d40b3b2ec98d40c7b8f82.pdf
  (read in Bengali, pages 2–8).
* **[P2]** bKash, *Subscription Payment – Terms & Conditions*: https://www.bkash.com/en/page/subscription-payment-terms-conditions
* **[P3]** bKash Developer Portal, *FAQ* (Checkout, Tokenized Checkout, Direct Charge, Linked Apps, Dynamic Charging, refund
  timeline, B2B Payout, M2M): https://developer.bka.sh/docs/faq
* **[P4]** bKash Developer Portal, *Refund Transaction*: https://developer.bka.sh/docs/refund-transaction ; *Refund error codes*:
  https://developer.bka.sh/docs/refund-error-codes
* **[P5]** bKash Developer Portal, *Create Agreement*: https://developer.bka.sh/docs/create-agreement-1 ; *Create Payment with
  Agreement*: https://developer.bka.sh/docs/create-payment-with-agreement ; *Capture Payment with Agreement*:
  https://developer.bka.sh/docs/capture-payment-with-agreement
* **[P6]** bKash Developer Portal, *Tokenized Auth & Capture*: https://developer.bka.sh/docs/tokenized-auth-capture
* **[P7]** bKash Developer Portal, *Common Features* (search, query, payout, webhook IPN): https://developer.bka.sh/docs/common-features
* **[P8]** *ভোক্তা অধিকার সংরক্ষণ আইন, ২০০৯* (Consumers' Right Protection Act 2009, Act 26 of 2009), Laws of Bangladesh: index
  http://bdlaws.minlaw.gov.bd/act-1014.html ; s.45 http://bdlaws.minlaw.gov.bd/act-1014/section-39153.html ; s.76
  http://bdlaws.minlaw.gov.bd/act-1014/section-39187.html (s.44 title from the index).
* **[P9]** National Board of Revenue, VAT Wing, *২০২৬-২০২৭ অর্থবছরের বাজেটে … মূল্য সংযোজন কর … নির্দেশনা* (VAT instruction on the
  FY2026-27 budget changes), ref. 08.01.0000.068.16.002.16/148, 11 June 2026:
  https://nbr.gov.bd/uploads/publications/VAT-Instruction_(2026-27).pdf (items 5 [s.4(3)], 10 [Rule 40], 16 [s.107(2ka)]).
* **[P10]** bKash Developer Portal, *Product Overview*: https://developer.bka.sh/docs

**Reputable secondary**

* **[S1]** VDB Loi, *Bangladesh: New rules for e-commerce marketplaces …* (client briefing note, 20 Oct 2021):
  https://www.vdb-loi.com/wp-content/uploads/2021/10/Bangladesh-New-Rules-for-E-Commerce-Marketplaces-Need-to-Register-Deliver-within-5-or-10-days.pdf
* **[S2]** The Daily Star (Law Desk), *An overview of the Digital Commerce Operation Guidelines 2021* (12 Jul 2021):
  https://www.thedailystar.net/law-our-rights/news/overview-the-digital-commerce-operation-guidelines-2021-2128871
* **[S3]** The Business Standard, *No more direct payments into e-commerce accounts* (2021; BB instruction of 30 Jun 2021):
  https://www.tbsnews.net/economy/no-more-direct-payments-e-commerce-accounts-293197
* **[S4]** The Business Standard, *BB formulates digital payment policies with quick refund, penalty provisions* (Sep 2023):
  https://www.tbsnews.net/economy/banking/bb-formulates-digital-payment-policies-quick-refund-penalty-provisions-707838
* **[S5]** The Daily Star, *E-commerce to face more scrutiny as BB makes rules to stop fraud* (27 Sep 2023):
  https://www.thedailystar.net/business/economy/news/e-commerce-face-more-scrutiny-bb-makes-rules-stop-fraud-3428806
* **[S6]** The Financial Express, *Parliament passes Payment and Settlement System Bill, 2024* (2 Jul 2024):
  https://thefinancialexpress.com.bd/national/parliament-passes-payment-and-settlement-system-bill-2024
* **[S7]** The Financial Express, *Bangladesh Bank warns against 22 illegal online payment platforms* (28 Sep 2026):
  https://thefinancialexpress.com.bd/trade/bangladesh-bank-warns-against-22-illegal-online-payment-platforms
* **[S8]** The Financial Express, *bKash account transaction limit raised* (30 Mar 2025):
  https://today.thefinancialexpress.com.bd/trade-market/bkash-account-transaction-limit-raised-1743270235
* **[S9]** ACNABIN (Baker Tilly International), *Important Changes Introduced by the Finance Ordinance, 2025*:
  https://bti-global.files.svdcdn.com/production/network/bangladesh/documents/Reports/Important-Changes-Introduced-by-the-Finance-Ordinance-2025-Book.pdf
* **[S10]** Tuhin & Partners, *The Finance Act 2026: A Practitioner's Guide* (1st ed., July 2026):
  https://tnp.legal/wp-content/uploads/2026/07/TNP_Finance_Act_2026_Briefing.pdf
* **[S11]** KPMG in Bangladesh / Rahman Rahman Huq, *Bangladesh Tax 2026*:
  https://assets.kpmg.com/content/dam/kpmg/bd/pdf/Tax/Bangladesh_Tax_2026.pdf
* **[S12]** The Business Standard, *Govt issues gazettes of 2 landmark ordinances on data protection, governance*:
  https://www.tbsnews.net/bangladesh/govt-issues-gazettes-2-landmark-ordinances-data-protection-governance-1281356 ; The Daily
  Star, *Bangladesh's Personal Data Protection Ordinance 2025: key takeaways*:
  https://www.thedailystar.net/tech-startup/news/bangladeshs-personal-data-protection-ordinance-2025-key-takeaways-4015401
  (search-result content; pages not opened)
* **[S13]** Digital Policy Alert, *Personal Data Protection (Amendment) Ordinance, 2026 (Ordinance No. 23 of 2026)*:
  https://digitalpolicyalert.org/change/18757-personal-data-protection-amendment-ordinance-2026-ordinance-no-23-of-2026
* **[S14]** Digital Policy Alert, *Cyber Security Ordinance, 2025 (Ordinance No. 25 of 2025) enters into force*:
  https://digitalpolicyalert.org/event/38587-cyber-security-ordinance-2025-ordinance-no-25-of-2025-enters-into-force
* **[S15]** Dhaka Tribune, *Govt drafts policy for mandatory registration of digital ads* (2026, draft Cross-Border Digital Trade
  Policy 2026): https://www.dhakatribune.com/business/416168/govt-drafts-policy-for-mandatory-registration-of
* **[S16]** Templars / Standard Chartered, *Guide to Payment Regulations, Edition 2 — Bangladesh* (2024):
  https://www.templars-law.com/app/uploads/2024/03/Standard-Chartered-Guide-to-Payment-Regulations-Edition-2.pdf (search-result content)
* **[S17]** Business Insider Bangladesh, *E-commerce firms must deliver goods in 5 days if paid advance*:
  https://www.businessinsiderbd.com/trade/news/7381/e-commerce-firms-must-deliver-goods-in-5-days-if-paid-advance ; Dhaka Tribune,
  *E-commerce products have to be delivered within 5-10 days*: https://www.dhakatribune.com/business/251123/e-commerce-products-have-to-be-delivered-within
  (the "72 hours" reports)
* **[S18]** Dhaka Tribune, *All Facebook based e-comm business have to register within 2 months of DBID guideline being published*:
  https://www.dhakatribune.com/business/273675/all-facebook-based-e-comm-business-have-to
* **[S19]** The Daily Star, *Draft digital commerce act draws mixed reactions*:
  https://www.thedailystar.net/business/economy/news/draft-digital-commerce-act-draws-mixed-reactions-3233206
* **[S20]** New Age, *BB to form escrow implementation committee for e-commerce sector*:
  https://www.newagebd.net/article/213873/bb-to-form-escrow-implementation-committee-for-e-commerce-sector (search-result content)
* **[S21]** The Daily Star, *Govt restores monthly VAT returns* (16 Oct 2026; VAT and SD (Amendment) Ordinance 2026, gazetted
  14 Oct 2026): https://www.thedailystar.net/business/economy/news/govt-restores-monthly-vat-returns-4299721

**Weak secondary (used only with a counsel question attached)**

* **[W1]** nsave, *Dual-currency card limit in Bangladesh: ads and online payments (2026)* (4 Nov 2026):
  https://www.nsave.com/article/dual-currency-card-limits-bangladesh
* **[W2]** Search-result summaries on bKash merchant and PRA onboarding (World Bank *Merchant Onboarding Toolkit*,
  bkash.com business pages, blogs): https://documents1.worldbank.org/curated/en/399121562045068486/pdf/Merchant-Onboarding-Toolkit.pdf ;
  https://www.bkash.com/en/page/personal-retail-account (not readable, bot protection)
* **[W3]** `bkash-rs` (third-party Rust client; SNS-style webhook verification): https://github.com/dibakarsutradhar/bkash-rs
* **[W4]** Moneybag, *Gateway fees breakdown: bKash vs cards in 2026*: https://moneybag.com.bd/gateway-fees-breakdown-bkash-vs-cards/ ;
  The Daily Star, *Bangla QR adoption faces resistance over merchant fees*:
  https://www.thedailystar.net/business/economy/news/bangla-qr-adoption-faces-resistance-over-merchant-fees-4236621 (search-result content)
* **[W5]** Search-result summaries on VAT for software/ITES in FY2025-27 (blogs incl. rakibhassan.eu, financfy.com,
  bdadvocacy.com) — conflicting.
* **[W6]** Search-result summaries on the ITES exemption's bank-transfer condition (trw.co and others), consistent with [S9].
