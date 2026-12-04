# Stripe and Bangladeshi cardholders (Flow A contingency) — and Stripe Connect account types and liability

> **Naming note (2026-12-04).** Written under the code name **Sola**; the product is now **owletly** ([ADR-0023](../../adr/0023-rebrand-to-owletly.md), D-661 to D-664). This record keeps its original wording: read "Sola" as owletly, "sola books", "sola closer" and the other sola product names as owlERP, owlKEEPER and so on (the map is in the glossary), and "the SOLA team" as the owletly team. Internal identifiers (`sola-core`, `sola-brain`, `SOLA_*`, `@sola/*`, `X-Sola-*`, stream `SOLA`) are unchanged on purpose. The settlement-account names (patiHash, Lumetrix) are legal entities and did not change; the issuer line now reads `patiHash · Owletly team` and `Lumetrix · Owletly team`.

> Status: **Living** · Owner: `billing` module team (sections 2–7) and `payments` module team (section 8) · Drafted by engineering (integration research) 2026-12-03 ·
> **Research, not legal or tax advice**
> Decisions: [D-585, D-586](../../decisions/decision-log.md) (contingency built **dormant**; D-586 supersedes D-508's "never offered the Stripe rail" **only while the contingency
> switch is on**; live use waits on counsel), [ADR-0021](../../adr/0021-payment-providers.md), [ADR-0022](../../adr/0022-tax-per-market-country-locked.md) (country lock), D-057, D-060 ·
> Related research: [`kb/legal/bangladesh-payments-and-bkash.md`](../../legal/bangladesh-payments-and-bkash.md) §1 item 8, §4.8, §6 R22, §8 Q13–Q14; decision report
> [`decision-bank-v0.3.json`](../../product/decision-bank-v0.3.json) P1-16 · Companion: [`sslcommerz.md`](sslcommerz.md) · Runbook: [`runbooks/payments.md`](../../runbooks/payments.md)
>
> Source tags (section 11, each with its access date): **[P]** Stripe's own documentation, pricing or policy pages; **[I]** Sola's own KB or code; **[W]** weak secondary
> (only as cited by our legal research); **[U]** unconfirmed or inferred — test in Stripe test mode or ask Stripe / counsel before relying on it.

Contents: 1 Summary · 2 Can the team's Australian Stripe account charge Bangladesh-issued cards? · 3 Currency: BDT or USD · 4 Restrictions on Bangladesh as a customer country ·
5 3-D Secure · 6 What our legal research says about Bangladesh Bank card limits · 7 Flow A contingency design notes and verification sequence ·
8 Stripe Connect account types and liability (Flow B) · 9 What we could not confirm · 10 Questions · 11 Sources

---

## 1. Summary

1. **Yes, technically.** Stripe accepts Visa and Mastercard from "All countries" (account country) with customers "Global" [P: ST1]; Bangladesh is not among the jurisdictions
   Stripe names as prohibited [P: ST2]. A Bangladeshi card must itself be enabled for international online use; whether it is, and within which Bangladesh Bank limits, is the
   cardholder's bank's matter (section 6) [I, W].
2. **BDT is a supported presentment currency** for an Australian Stripe account (two-decimal, not excluded for Amex) [P: ST3]. **Recommendation: charge Bangladeshi workspaces in
   USD**, not BDT (section 3): the payment is cross-border whatever the currency, Bangladesh Bank limits are expressed in USD, BDT would add Stripe's 2 % conversion on top of
   the international-card rate, and USD is already a Sola billing currency.
3. **No Stripe restriction on Bangladesh as a customer country** was found beyond the general prohibited-jurisdiction and sanctions rules [P: ST2]. Stripe still does **not**
   onboard Bangladesh-registered businesses (no "BD" in the Express / Custom country lists; Bangladesh absent from stripe.com/global) [P: ST6, ST11] — irrelevant to Flow A,
   where the seller is Lumetrix.
4. **3-D Secure:** Stripe triggers it when a regulation mandates it, when the issuer soft-declines, through Radar rules, or when requested; Stripe Checkout runs the challenge
   [P: ST4]. A renewal that needs authentication produces `invoice.payment_action_required` and `invoice.payment_failed` with the PaymentIntent in `requires_action` [P: ST5];
   Sola's billing endpoint does not subscribe to `invoice.payment_action_required` today [I] — section 5 says what to do.
5. **Legal research (unchanged, not re-opened here):** individual online card payments capped at **USD 300 per transaction**; business card quotas such as **USD 40,000 a year
   for BASIS members** and **USD 10,000 for e-CAB members**; 15 % VAT on imported services deducted by the bank; possible withholding; Lumetrix's possible digital-PE / DBID
   exposure — all **for counsel** (legal Q14, decision report P1-16) [I, W].
6. **Connect (Flow B, international merchants):** Sola creates **Express** accounts and makes **direct charges** [I]. Under Stripe's documentation that makes the **platform —
   the team's Stripe account, held by Lumetrix — liable for negative balances and for fraud and dispute losses** that a merchant's balance cannot cover [P: ST6, ST7, ST8].
   **Recommendation: Standard-equivalent connected accounts** (controller `losses.payments=stripe`, `fees.payer=account`, `requirement_collection=stripe`,
   `stripe_dashboard.type=full`) with **direct charges and no application fee** — this keeps Sola and Lumetrix out of buyer payments, as the founders require (section 8).

## 2. Can the team's Australian Stripe account charge Bangladesh-issued cards?

| Question | Answer | Source |
|---|---|---|
| Card brands an AU account accepts, and from where | Visa: account country "All countries", customer country "Global", 3-D Secure supported. Mastercard: same. American Express: all account countries except Brazil, Malaysia, Thailand and the UAE; customers "Global, except India" | [P: ST1] |
| Is Bangladesh a prohibited customer jurisdiction? | No. Stripe names "Cuba, Iran, North Korea, Syria and the Crimea, Donetsk and Luhansk Regions" (list "not exhaustive"), plus sanctioned persons | [P: ST2] |
| Does the customer's card need anything? | A Bangladeshi card must be usable for international online payments (dual-currency / international card) and is subject to Bangladesh Bank FE limits | [I: legal §4.8; W1] |
| Can a Bangladeshi **business** be the Stripe seller? | No — that is why Flow A's Stripe rail is Lumetrix's account and why Flow B in Bangladesh uses a local gateway ([`sslcommerz.md`](sslcommerz.md)) | [P: ST6, ST11; I: ADR-0021] |

Stripe states that if the payment method and the business are in different countries the card issuer "might also charge the customer … regardless of the currency used"
[P: ST3]: a Lumetrix charge is cross-border for a Bangladeshi cardholder in any currency.

## 3. Currency: BDT or USD

**Facts.** Stripe's supported presentment currencies for an account in Australia include **`bdt`** (134 currencies listed for AU; BDT is not zero-decimal, so `amount` is in
paisa, and it is not in the "no Amex" list) [P: ST3]. Minimum charge is set by the settlement currency (A$0.50 for AUD) [P: ST3]. Australian card pricing: 1.65 % + A$0.30
for domestic cards, **3.5 % + A$0.30 for international cards, plus 2 % if currency conversion is required**; Billing pay-as-you-go **0.7 %** of Billing volume [P: ST9]
(the page notes lower pricing from 1 Apr 2027). If the charge currency differs from the settlement currency Stripe converts; an account can settle in additional currencies
(non-AUD bank accounts are supported for Australian accounts) [P: ST3, ST10].

| Option | For | Against |
|---|---|---|
| **BDT** | the merchant sees its home currency; plan prices already exist in BDT | +2 % Stripe conversion into AUD (no BDT payout account for an AU entity [U]); still cross-border for the issuer; Bangladesh Bank limits are in USD so the USD equivalent the bank books is not the price shown; the bank's own FX margin on top [U] |
| **USD** (recommended) | Sola's international price list is already USD / AUD (`billing` plans: USD 12 / 39 / 119 placeholders) [I]; Bangladesh Bank quotas and the dual-currency card's international part are in USD [I: legal §4.8, W1]; no Stripe conversion if Lumetrix settles USD [U: needs a USD bank account and USD settlement enabled] | the merchant sees a foreign currency; USD prices are still placeholders [I] |
| AUD | no Stripe conversion (default settlement) | double conversion for the cardholder (AUD→USD→BDT at the bank) [U]; least familiar to Bangladeshi merchants |

**Recommendation: USD.** Use the plan's USD price; enable USD settlement on Lumetrix's account if the finance team wants to avoid the 2 % (a business choice). Showing an
approximate BDT figure for information is fine; charge in USD. The invoice and its tax treatment follow ADR-0022 (Lumetrix issues), see section 7.

## 4. Restrictions on Bangladesh as a customer country

* **None specific** in Stripe's documentation we read: Bangladesh is neither a prohibited jurisdiction [P: ST2] nor excluded from Visa / Mastercard acceptance [P: ST1].
* Stripe can decline or review individual payments (Radar) and issuers can block cross-border e-commerce or specific merchant categories; Bangladeshi issuers' behaviour
  towards a foreign SaaS charge is **not documented anywhere we could read** [U] — the Stripe test-mode run cannot prove it; a first live payment from an internal Bangladeshi
  card (after counsel) is the only real test.
* Customer tax ID: Stripe Billing supports the tax ID type **`bd_bin`** ("Bangladesh Business Identification Number", e.g. `123456789-0123`) on customers and invoices [P: ST12],
  which fits ADR-0022's "declared business with a tax ID" evidence for Lumetrix's export treatment.

## 5. 3-D Secure

* Stripe "triggers 3DS automatically if mandated by regulations such as Strong Customer Authentication in Europe, industry guidelines such as the Credit Card Security
  Guidelines in Japan, if requested by an issuer with a soft decline code, or if certain Stripe optimisations apply"; Radar rules or the API
  (`payment_method_options[card][request_three_d_secure]` = `any` / `challenge`) can request it; "not all transactions support 3DS, for example wallets or off-session
  payments" [P: ST4]. Bangladesh is not in Stripe's list of SCA-type regimes (EEA, UK, India, Japan, Australia) [P: ST4]; whether Bangladeshi issuers soft-decline for 3DS on
  foreign merchants is [U]. Bangladeshi acquiring treats non-3DS cards as risky ([`sslcommerz.md`](sslcommerz.md) §8), which suggests issuers support it.
* **First payment** (Stripe Checkout, subscription mode): the hosted page runs 3DS; the subscription is `incomplete` until paid, and expires (`incomplete_expired`) if unpaid
  within **23 hours** [P: ST5].
* **Renewals** (off-session): if the issuer requires authentication, the PaymentIntent is `requires_action`, Stripe sends **`invoice.payment_action_required`** and
  `invoice.payment_failed`; for renewals the subscription becomes `past_due` and follows the retry settings [P: ST5]. Stripe can email "a Stripe-hosted link for customers to
  confirm their payments when required" (Billing → Subscriptions and emails) [P: ST13].
* **Sola today** [I]: the Billing endpoint listens to `checkout.session.completed`, `customer.subscription.created/.updated/.deleted`, `invoice.paid`,
  `invoice.payment_failed` (runbook §4). `invoice.payment_failed` already starts dunning, so state stays correct; the **merchant is not told it must authenticate**.
  Before the contingency goes live: either turn on Stripe's hosted confirmation email on Lumetrix's account, or subscribe to `invoice.payment_action_required` and put the
  invoice's `hosted_invoice_url` in the dunning notice (recorded as a gap, section 9).

## 6. What our legal research says about Bangladesh Bank card limits (cited, not extended)

From [`kb/legal/bangladesh-payments-and-bkash.md`](../../legal/bangladesh-payments-and-bkash.md) — research, not reviewed by counsel; **no new legal conclusion is drawn here**:

* §1 item 8 and §4.8: "international-card online payments by individuals for legitimate goods and services (software, e-books, subscriptions) up to **USD 300 per
  transaction**, from the travel quota plus up to USD 1,000 a year; business quotas include **USD 40,000/year for BASIS-member IT firms** and **USD 10,000/year for e-CAB
  members**, with banks checking applicable taxes (latest circular reported as FEPD-1 Circular 40, 30 Sep 2026)" — source **[W1]** (nsave, 4 Nov 2026), a *weak* source;
  "The circular PDFs could not be read".
* §4.8: a Bangladeshi business paying a foreign SaaS faces **15 % VAT on imported services deducted by its bank** and possibly **income-tax withholding** on the payment to a
  non-resident [S10 there]; Lumetrix billing Bangladeshi merchants directly "could create Bangladeshi tax exposure for Lumetrix (digital PE at 100,000 subscribers; DBID
  registration for foreign sellers under the draft 2026 policy)" [S10, S15 there].
* §6 R22 and D-508 drew the original constraint (BD workspaces billed in BDT by patiHash; Stripe rail never offered); **D-586 supersedes it only while the contingency switch is
  on** and keeps live use gated on counsel.
* §8 **Q14** (open): "Does Lumetrix acquire any Bangladeshi obligation … if Bangladeshi businesses subscribe on the Stripe rail with overseas cards? Should the product refuse
  a Bangladeshi-registered business on that rail?"; decision report **P1-16** (open): the written patiHash–Lumetrix agreement before any money moves between the entities.

For orientation only (arithmetic, not a legal reading): the monthly USD placeholder prices in `billing` (12, 39, 119) are each below the USD 300 per-transaction figure the
research reports for individuals; which limit applies to a business paying Sola, and the annual quotas, are counsel's questions.

## 7. Flow A contingency design notes and verification sequence

What the existing Stripe Billing path (ADR-0021 §6, `billing` module, `provider_managed`) needs to serve a **Bangladeshi** workspace while the switch is on — notes for the
implementer, not a design decision:

| Topic | Note |
|---|---|
| Gating | offered only to `BD` workspaces and only while the operator switch is on (flag visible and audited in ops; off by default). Today ADR-0022 §6 refuses "Lumetrix · Bangladesh" with 422 `billing_country_locked` [I]: the contingency relaxes exactly that row while the switch is on, nothing else |
| Settlement account and holder | the Stripe account, holder **Lumetrix** (revenue report: account `stripe`, holder `lumetrix`, never netted with patiHash) [I: ADR-0021 v0.3 note] |
| Currency | USD (section 3) |
| Tax | Lumetrix issues under `AU_GST`; a Bangladeshi **business** with a tax ID and no Australian establishment fits `GST_EXPORT` per ADR-0022 §6; collect `bd_bin` (section 4). Counsel and the Australian tax agent decide before live (ADR-0022 G3, legal Q14) [I] |
| Checkout | Stripe Checkout in `subscription` mode on the team's account (no `Stripe-Account` header: Sola is the seller of its own subscription), `billing_address_collection=required` for the country evidence, `tax_id_collection` for `bd_bin`, `customer` metadata with the Sola tenant id and `country=BD` [P: ST5, ST12; I] |
| Webhooks | existing Billing endpoint `/hooks/billing/stripe` (signature verified before parsing); add `invoice.payment_action_required` (section 5) |
| Switch turned off | new purchases and plan changes stop at once; what happens to **running** Stripe subscriptions of Bangladeshi workspaces (run to period end, cancel at period end, move to bKash / Nagad invoices) is a founders' decision (section 10) |

**As built (2026-12-03, added by the KB editor; design [`billing.md`](../modules/billing.md) §3.10, decisions D-609 to D-619).** The notes above held, with these differences: the subscription **moves** to the Lumetrix / Stripe rail as a whole (issuer and holder Lumetrix, USD, `SOLA-INT` numbering), and the card never pays a BDT invoice (D-609, D-611); the country lock is relaxed for exactly the pair "international issuer, Bangladeshi customer" and
only while the switch is on or the subscription is marked `bd_card` (ADR-0022 [v0.4 note](../../adr/0022-tax-per-market-country-locked.md)); without the export evidence the purchase is **held for review** (422 `tax_review_required`), never taxed with `GST10` (D-610); **the BIN is not sent to Stripe** as a `bd_bin` tax id and `tax_id_collection` is not used (D-618, a gap: the combination with an existing customer needs extra
`customer_update` parameters that were not tested); `billing_address_collection=required`, Sola's markers on the customer and the subscription, and the 0 % export tax rate **are** used; switching off keeps running card subscriptions running (503 `card_contingency_off` for new purchases, D-614; the founders' question stands); and in live mode the switch is refused until counsel's clearance is recorded (D-615).

**Verify before trusting** (Stripe events are signed — HMAC-SHA256 `Stripe-Signature`, tolerance and replay window, already implemented — and the billing module pulls the
object before applying money because this rail is cross-border and dormant by default):

```mermaid
sequenceDiagram
    autonumber
    participant M as Merchant owner browser
    participant B as billing module
    participant S as Stripe (team account, Lumetrix)
    participant H as hooks/billing/stripe
    participant DB as Postgres
    M->>B: choose plan, pay by card (BD workspace, contingency switch on)
    B->>B: check pack BD, switch on, tax profile complete, currency USD
    B->>S: create Checkout Session, mode subscription, idempotency key
    S-->>B: session id and hosted url
    B-->>M: redirect to the Stripe hosted page
    M->>S: card entry and 3-D Secure on Stripe
    S->>H: invoice.paid or checkout.session.completed with Stripe-Signature
    H->>H: verify HMAC over timestamp and raw body, tolerance, replay window
    H->>DB: insert webhook event keyed by Stripe event id, digest only
    H-->>S: 200 once persisted
    B->>S: retrieve invoice and subscription (pull)
    S-->>B: status paid, amount, currency, customer, subscription metadata
    alt tenant metadata, amount, currency and customer match
        B->>DB: one transaction - invoice paid, subscription active, revenue on account stripe, holder lumetrix
    else mismatch or unknown tenant
        B->>DB: no state change, mismatch recorded for ops
    end
    S-->>M: redirect to success url, never trusted
    M->>B: return page shows the state already verified
```

## 8. Stripe Connect account types and liability (Flow B, international merchants)

> **As built (2026-12-03, added by the KB editor).** This section was written before the code changed and describes Sola's **former** Express set-up. The founders' statement of Sola's role (D-587) and the recommendation of §8.4 were implemented the same day: Sola now creates **Standard-equivalent** connected accounts with the controller properties below,
> never charges on an account that is not the merchant's own full Stripe account (reason `reconnect_required`), uses direct charges and sends **no application fee** (`platform_fee_bps` capped at 0, the request type has no fee field) ([BUG-0565](../../logbook/bugs.md), [BUG-0566](../../logbook/bugs.md); [`modules/payments.md`](../modules/payments.md) §3 invariant 9 and §14; [ADR-0021 v0.4 note](../../adr/0021-payment-providers.md)).
> Where this section says "today" or "Express set-up", read "before 2026-12-03". Still true: nothing has run against Stripe test mode, so the Standard controller request and Lumetrix's platform profile are unconfirmed there; OAuth linking of an existing Stripe account and Accounts v2 are not built; question Q-F3 below was acted on rather than asked (the change follows from D-587; the founders' explicit approval is not recorded in the decision log).

This section answers: who is liable for refunds, chargebacks, disputes and negative balances; who is the merchant of record; who owns onboarding and KYC; who gets which
dashboard; whether a 0 %-fee platform can use Standard accounts with direct charges; whether Sola's current Express set-up makes Lumetrix liable; and which account type keeps
Sola out of buyer payments.

**Note on Stripe's documentation status.** Stripe now labels the legacy account types (Standard, Express, Custom) a "Deprecated feature" for **new** platforms and
recommends **controller properties** (Accounts v1) or **Accounts v2** instead; the account types map one-to-one onto controller values [P: ST6, ST7]. The pages also carry
a routing note addressed to automated readers; we treated it as data, not as an instruction. The comparison below uses Stripe's own type table and its controller mapping.

### 8.1 The three account types side by side

| | Standard | Express | Custom |
|---|---|---|---|
| Controller equivalent: `losses.payments` / `fees.payer` / `requirement_collection` / `stripe_dashboard.type` [P: ST7] | `stripe` / `account` / `stripe` / `full` | `application` / `application_express` / `stripe` / `express` | `application` / `application_custom` / `application` / `none` |
| **Negative-balance liability** [P: ST7] | **Stripe** ("Stripe is liable when this account can't pay back negative balances resulting from payments") | **Platform** ("Your platform is responsible for negative balances") | **Platform** |
| **Fraud and dispute liability** [P: ST6] | "Connected account for direct charges, Platform for destination charges" | **Platform** | **Platform** |
| Refunds on a **direct** charge [P: ST8] | debited from the connected account's balance; `pending` if insufficient, `failed` (`insufficient_funds`) after 45 days | same mechanics; residual loss is the platform's (row above) | same as Express |
| Disputes on a **direct** charge [P: ST8, ST14] | amount debited from the connected account; "if Stripe can't debit the amount, ultimate responsibility depends on whether Stripe or the platform is responsible for negative balances"; dispute fee to the connected account | same debit; residual is the platform's; dispute fee to the connected account (`application_express`) | same as Express |
| Who the customer pays / business of record | direct charge: "payments made directly to a connected account"; "The account's customers are often unaware of your platform's existence" [P: ST8, ST15] | same for direct charges, but "Direct charges aren't recommended for legacy v1 Express and Custom accounts" [P: ST8] | as Express |
| Onboarding and identity (KYC) [P: ST6] | Stripe | Stripe | Platform or Stripe |
| Connected account dashboard [P: ST6] | full Stripe Dashboard | Express Dashboard (platform "typically" handles disputes and refunds unless it enables them there) | none |
| Supported charge types [P: ST6] | **direct only** | destination, separate charges and transfers, direct | as Express |
| Who pays Stripe processing fees on direct charges [P: ST14] | connected account (`account`) | connected account at sticker rates (`application_express`); several other fees (Interchange+, Instant / Premium payouts, Billing, Tax, Card Account Updater) billed to the **platform** | as Express (`application_custom`) |
| Extra platform cost [P: ST6, ST16] | none ("Stripe handles pricing for your users": "No fees for your platform") | "There's an additional cost for using Express or Custom connected accounts"; AU "You handle pricing": A$2 per monthly active account, 0.25 % + A$0.25 per payout | as Express |
| Stripe's stated fit [P: ST6] | "store builders, such as Shopify, and Software as a Service (SaaS) platforms" | marketplaces (home rental, ride-hailing) | fully white-labelled platforms |
| Platform duties [P: ST17] | — | "Because your platform is responsible for losses incurred by Express connected accounts, you must closely examine all accounts that sign up through your platform for potential fraud" | as Express, plus all KYC handling |

Stripe's own advice for new platforms: "We advise that new platforms have Stripe take responsibility for negative balances on connected accounts. Only consider taking
responsibility as the platform if you're confident in your ability to manage merchant risk." [P: ST18]

### 8.2 Can a platform with a 0 % application fee use Standard accounts with direct charges?

**Yes.** Standard accounts support direct charges (their only charge type) [P: ST6]; an application fee is optional — `payment_intent_data[application_fee_amount]` "must be
positive and less than the amount of the charge" **when present** [P: ST15], and Sola already omits it when `platform_fee_bps` is 0 [I: `modules/payments/service.go`]. Direct
charges need the connected account's `card_payments` capability [P: ST8]. Under "Stripe handles pricing for your users" the platform pays no account or payout fees [P: ST16].
Direct charges "work best for platforms that provide software as a service" and Stripe recommends them "for connected accounts that have access to the full Stripe Dashboard"
[P: ST8, ST15].

### 8.3 What Sola does today, and what it means

[I] `services/core/internal/integrations/payment/stripe_connect.go` creates accounts with **`type=express`** and requests `card_payments` and `transfers`; Flow B charges are
**direct charges** with the `Stripe-Account` header (`stripe.go`), application fee from the operator-only `platform_fee_bps` (default 0, not sent at 0); the runbook (§4) says
"the merchant is the merchant of record, the Stripe fee is the merchant's".

**Plainly:** yes — with Express connected accounts the **platform, i.e. the team's Stripe account held by Lumetrix, is liable**: Stripe's table puts fraud and dispute
liability on the platform for Express, and Express maps to `losses.payments = application` ("Your platform is responsible for negative balances") [P: ST6, ST7, ST17]. In
everyday operation refunds and chargebacks are debited from the merchant's own Stripe balance (direct charges) [P: ST8], so Lumetrix pays only what a merchant's balance
cannot cover — but that residual exposure to buyer payments exists, and it contradicts the founders' rule that Sola never carries buyer-payment risk. The same choice also:
uses a charge type Stripe does not recommend for legacy Express accounts [P: ST8]; may cost Lumetrix A$2 per active merchant per month plus per-payout fees [P: ST6, ST16]
[U: confirm the pricing model on Lumetrix's account]; and gives merchants only the Express Dashboard, where disputes and refunds are handled by the platform unless enabled —
while runbook §7 tells merchants to submit dispute evidence "in the merchant's Stripe dashboard" [I].

```mermaid
flowchart TB
    buyer["Buyer pays the merchant on Stripe Checkout"] --> charge["Direct charge on the merchant's connected account"]
    charge --> bal["Refunds, chargebacks and fees debit the merchant's Stripe balance"]
    bal --> enough{"Merchant balance covers it?"}
    enough -->|"yes"| done["Merchant bears it - Sola and Lumetrix untouched"]
    enough -->|"no, negative balance"| who{"controller.losses.payments"}
    who -->|"stripe - Standard"| stripe["Stripe bears the unrecovered loss"]
    who -->|"application - Express today"| lumetrix["Platform bears it - the team's Stripe account held by Lumetrix"]
```

### 8.4 Recommendation

Use **Standard-equivalent connected accounts with direct charges and no application fee**:

* Create accounts with controller properties `controller[losses][payments]=stripe`, `controller[fees][payer]=account`, `controller[requirement_collection]=stripe`,
  `controller[stripe_dashboard][type]=full` (the Standard mapping; omitting all controller properties yields the same defaults) [P: ST7], or the Accounts v2 equivalent
  Stripe now recommends for SaaS platforms [P: ST19]; merchants who already have a Stripe account connect with OAuth [P: ST20]. Onboarding stays Stripe-hosted (Account
  Links, `type=account_onboarding`), so Sola never collects KYC data [P: ST20].
* Keep **direct charges** (`Stripe-Account` header) and **no application fee** (`platform_fee_bps` 0). The merchant then has its own full Stripe relationship and Dashboard,
  the payment is the merchant's, Stripe debits refunds, disputes and fees from the merchant, and an unrecoverable negative balance is **Stripe's**, not Lumetrix's [P: ST7, ST8].
* Account type and dashboard cannot be changed after creation ("After you create a connected account, you can't change its type"; dashboard type immutable) [P: ST6, ST7].
  **Nothing is live** [I: ADR-0021 status], so changing the creation call before the live gate needs no migration; any Express **test** accounts are simply replaced.
* Lumetrix still has the platform's own duties under Stripe's Connect terms (for example its own account's balance, the platform profile, data handling) [P: ST7, ST17];
  confirm in Stripe's platform profile that Lumetrix is set up as a SaaS platform where Stripe handles pricing [U].

This affects code and documents owned by the payments team (not changed by this research): the account-creation call in `stripe_connect.go`, `payments.md` (Express wording),
runbook §4 (onboarding) and §7 (disputes), ADR-0021 counsel item 6 (chargeback liability becomes the merchant's and Stripe's, not the platform's).

## 9. What we could not confirm

* How Bangladeshi issuers treat a USD (or BDT) card-not-present charge from an Australian merchant: approval rates, MCC blocks, OTP / 3DS behaviour, the FX rate and margin.
* Whether Lumetrix's Stripe account can settle in USD (needs a USD bank account and the setting) and the effect on fees.
* Which Connect pricing model applies to Lumetrix's platform today and whether the A$2 / payout fees apply to its legacy Express accounts with direct charges.
* Everything in section 6 (the Bangladesh Bank circular itself was not readable; [W1] is weak).
* Whether Stripe's terms raise any issue with an Australian entity selling a subscription to Bangladeshi businesses (none found; not a legal review).

## 10. Questions

For the **founders**:

* **Q-F1.** Charge Bangladeshi workspaces in **USD** (recommended) or BDT on the contingency rail? Enable USD settlement on Lumetrix's account?
* **Q-F2.** When the contingency switch is turned **off**, what happens to Bangladeshi workspaces' running Stripe subscriptions: run to period end, cancel at period end, or
  move to bKash / Nagad invoices at the next renewal?
* **Q-F3.** Approve moving Flow B Connect from **Express** to **Standard-equivalent** accounts before any live traffic (section 8.4)?
* **Q-F4.** Turn on Stripe's hosted "confirm payment" email on Lumetrix's account, or have Sola's dunning notices carry the Stripe link (section 5)?

For **counsel and tax advisers** (existing items, not new conclusions): legal **Q14** and decision report **P1-16** gate live use (Lumetrix's Bangladeshi exposure; the
written patiHash–Lumetrix agreement); which Bangladesh Bank card limit applies to a business paying Sola by card and who bears the 15 % VAT deduction (legal §4.8);
the GST treatment of Lumetrix's invoices to Bangladeshi businesses (ADR-0022 G3); and ADR-0021 counsel item 6, which section 8 simplifies if accepted.

For **Stripe** (through the founders): the pricing model and fees for Lumetrix's Connect platform; confirmation that Standard-equivalent accounts with direct charges and no
application fee leave negative-balance liability with Stripe for Lumetrix's platform; any known issue accepting Bangladeshi-issued cards.

## 11. Sources

All accessed **2026-12-03**.

* **[ST1]** Stripe Docs, *Cards — Supported card brands* (online card brand capabilities table): https://docs.stripe.com/payments/cards/supported-card-brands (accessed 2026-12-03)
* **[ST2]** Stripe Support, *Financial Crimes Risk Appetite Policy Statement*: https://support.stripe.com/questions/financial-crimes-risk-appetite-policy-statement?locale=en-GB (accessed 2026-12-03);
  see also *Prohibited and Restricted Businesses*: https://stripe.com/legal/restricted-businesses (listed in search, not read in full) (accessed 2026-12-03)
* **[ST3]** Stripe Docs, *Supported currencies* (presentment currencies for account country AU; minimum amounts; conversion): https://docs.stripe.com/currencies?presentment-currency=AU (accessed 2026-12-03)
* **[ST4]** Stripe Docs, *3D Secure authentication* and *Authenticate with 3D Secure*: https://docs.stripe.com/payments/3d-secure , https://docs.stripe.com/payments/3d-secure/authentication-flow (accessed 2026-12-03)
* **[ST5]** Stripe Docs, *How subscriptions work* and *Using webhooks with subscriptions*: https://docs.stripe.com/billing/subscriptions/overview , https://docs.stripe.com/billing/subscriptions/webhooks (accessed 2026-12-03)
* **[ST6]** Stripe Docs, *Connected account types* (choose an account type; Express / Custom country lists): https://docs.stripe.com/connect/accounts (accessed 2026-12-03)
* **[ST7]** Stripe Docs, *Migrate to controller properties* (controller values per account type; compatibility rules): https://docs.stripe.com/connect/migrate-to-controller-properties (accessed 2026-12-03)
* **[ST8]** Stripe Docs, *Understand how charges work in a Connect integration* (charge types, refunds, disputes): https://docs.stripe.com/connect/charges (accessed 2026-12-03)
* **[ST9]** Stripe, *Pricing (Australia)*: https://stripe.com/au/pricing (accessed 2026-12-03)
* **[ST10]** Stripe Docs, *Settle in additional currencies* and *Receive payouts* (Australia bank accounts, non-AUD): https://docs.stripe.com/payments/currencies/settlement-payouts , https://docs.stripe.com/payouts (accessed 2026-12-03)
* **[ST11]** Stripe, *Global availability* (Bangladesh not listed): https://stripe.com/global (accessed 2026-12-03)
* **[ST12]** Stripe Docs, *Customer tax IDs* (`bd_bin`): https://docs.stripe.com/billing/customer/tax-ids (accessed 2026-12-03)
* **[ST13]** Stripe Docs, *Customer emails* (payments that require confirmation): https://docs.stripe.com/billing/revenue-recovery/customer-emails (accessed 2026-12-03)
* **[ST14]** Stripe Docs, *Fee behaviour on connected accounts* (fee payer table, dispute fees): https://docs.stripe.com/connect/direct-charges-fee-payer-behavior (accessed 2026-12-03)
* **[ST15]** Stripe Docs, *Create direct charges* (Stripe-hosted page variant; application fee rules): https://docs.stripe.com/connect/direct-charges?platform=web&ui=stripe-hosted (accessed 2026-12-03)
* **[ST16]** Stripe, *Connect pricing (Australia)*: https://stripe.com/au/connect/pricing (accessed 2026-12-03)
* **[ST17]** Stripe Docs, *Express connected accounts* (requirements, vetting for fraud): https://docs.stripe.com/connect/express-accounts (accessed 2026-12-03)
* **[ST18]** Stripe Docs, *Best practices for risk management* (negative balance liability): https://docs.stripe.com/connect/risk-management/best-practices (accessed 2026-12-03)
* **[ST19]** Stripe Docs, *Compare SaaS platform configurations for Accounts v1 and Accounts v2*: https://docs.stripe.com/connect/accounts-v2/saas-platform-payments-billing (accessed 2026-12-03)
* **[ST20]** Stripe Docs, *Standard connected accounts* (API creation, Account Links, OAuth): https://docs.stripe.com/connect/standard-accounts (accessed 2026-12-03)
* **[W1]** (as cited by our legal research, not re-read) nsave, *Dual-currency card limit in Bangladesh: ads and online payments (2026)* (4 Nov 2026):
  https://www.nsave.com/article/dual-currency-card-limits-bangladesh (accessed by the legal research; cited here 2026-12-03)
* Internal (read 2026-12-03): [`kb/legal/bangladesh-payments-and-bkash.md`](../../legal/bangladesh-payments-and-bkash.md) §1, §4.8, §6 R22, §8 Q13–Q14; [ADR-0021](../../adr/0021-payment-providers.md);
  [ADR-0022](../../adr/0022-tax-per-market-country-locked.md) §6; [`runbooks/payments.md`](../../runbooks/payments.md) §4, §7; decision log D-508, D-585, D-586; decision report P1-16;
  `services/core/internal/integrations/payment/stripe_connect.go`, `stripe.go`; `services/core/internal/modules/payments/service.go`; `services/core/internal/modules/billing/settings.go`.
