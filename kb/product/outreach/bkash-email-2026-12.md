# Email to bKash: written questions, developer support and onboarding

> Status: **Draft for the founders to send** · Owner: Founders (Lumetrix · Owletly team) · Created 2026-12-07 ·
> Drafted by engineering (outreach and legal drafting role, AI-assisted) · Not legal advice
>
> Founders' answers this follows: **P1-14** (Lumetrix sends the written questions and asks for developer support, as a
> separate email), **Q-2** (bKash has already replied to us), **P1-12** (bKash is in talks with us), **NEW-1** (Lumetrix holds
> every developer account), **B-01** and **NEW-4** (the name is "Owletly"; signer "Lumetrix · Owletly team"; patiHash is
> never shown publicly), **P1-09** (ask about escrow), **P2-09** (refund duplicate payments), **B-10 / NEW-7 / P2-05**
> (each module billed separately, so the subscription amount changes), **Q-1** (merchants keep their own payment accounts).
> The Nagad note is a separate file: [`nagad-note-2026-12.md`](nagad-note-2026-12.md).
>
> Research behind each question: [`legal/bangladesh-payments-and-bkash.md`](../../legal/bangladesh-payments-and-bkash.md)
> §3 (bKash products, limits, fees, refunds, API v2) and §8 Q4 to Q7 (questions for bKash).

## Before you send (checklist, do not send this part)

1. **Fill every `[PLACEHOLDER]`.** The earlier thread: the date of bKash's reply, the sender's name, any ticket or reference
   number, and the names of the people at bKash. Reply **inside the existing thread** so bKash's team sees the history (Q-2).
2. **Decide the entity sentence** (see the comment in the email). bKash will ask who holds the merchant account.
3. **Send from a working owletly.com mailbox** (for example `partnerships@owletly.com`, TODO) with SPF, DKIM and DMARC set
   on owletly.com, or the email may land in spam. A personal Gmail address weakens the request.
4. **Send no credentials, no NID or trade licence scans, and no attachments** with this email. bKash's onboarding team asks
   for documents through its own channel.
5. **Sign nothing yet.** If bKash sends a partner or merchant agreement, read it in full before signing (P1-05 and P1-20:
   no lawyer for now, so the founders read it themselves; record who read it and when in the decision log).
6. Record the sending date and the answers in `legal/bangladesh-payments-and-bkash.md` §8 (answers to Q4 to Q7) and as a
   decision-log row, so the settings that wait on them (limits, fees, refund window, `verified_by_adviser`) can be filled.

<!--
ENTITY CHECK (internal note, delete before sending).
bKash merchant accounts are opened by Bangladeshi businesses. bKash's onboarding asks for a trade licence, NID and contact
details, and since the Finance Act 2026 a BIN or VAT enlistment certificate is required to open any MFS merchant account
(VAT and SD Act 2012 s 4(3)(ঘ) as inserted; research §3.1, source [P9]). Lumetrix is an Australian business with no
Bangladeshi registration, so it cannot itself hold Owletly's own bKash merchant account. The design already has that
account held by patiHash (ADR-0021, D-397, runbooks/payments.md). NEW-1 (Lumetrix holds every developer account) still
works for the developer and sandbox side, but the merchant agreement for Owletly's subscription account will be signed by
the Bangladeshi entity.
B-01 keeps patiHash out of public view. bKash's know-your-customer process is not public: bKash, Nagad, the NBR and
Bangladesh Bank must be told who holds the account. Two ways to write the sentence:
  Option 1 (recommended): name the Bangladeshi entity in the email: "...operated in Bangladesh by [PATIHASH LEGAL NAME],
  which holds Owletly's bKash merchant account."
  Option 2: write "our Bangladeshi operating entity" (as below) and give its name when bKash asks.
Either way, copy the Bangladeshi entity's authorised signatory on the email, because bKash discusses an existing merchant
account only with its holder.
-->

---

**To:** [BKASH CONTACT NAME] <[BKASH CONTACT EMAIL]>
**Cc:** [BANGLADESH ENTITY SIGNATORY, see the entity check] · [SECOND FOUNDER]
**Subject:** Owletly and bKash: our written questions and a request for developer onboarding

*(Alternative subject lines: "Re: [SUBJECT OF BKASH'S REPLY]: written questions and developer support" (preferred when
replying in the thread) · "Owletly: payment gateway integration questions and sandbox request")*

Dear [BKASH CONTACT NAME],

Thank you for your reply of [DATE OF BKASH'S REPLY] [reference: [TICKET OR THREAD ID]]. As agreed, here are our questions
in writing, together with a request for developer support.

**About Owletly.** Owletly (owletly.com) is business-management software for Bangladeshi sellers: online shops,
social-commerce sellers and physical stores with one or more branches. It covers orders, stock, accounts, customer chats
and checks against fake cash-on-delivery orders. Owletly is developed by Lumetrix, an Australian business, and is operated
in Bangladesh by our Bangladeshi operating entity, [BANGLADESH ENTITY NAME, or delete per the entity check]. Owletly never
takes, holds or routes shoppers' money and takes no share of it: a shopper's payment goes straight into the merchant's own
account.

We would like to use bKash in two ways:

1. **Owletly's own subscriptions.** Bangladeshi businesses pay their Owletly subscription into Owletly's own bKash merchant
   account.
2. **Merchants' own checkout,** if bKash allows it. A merchant using Owletly accepts bKash on its own order and
   advance-delivery-fee pages, and the money goes into that merchant's own bKash merchant account.

**Our questions**

*Working with merchants' bKash accounts*

1. May Owletly integrate merchants' own bKash merchant accounts as a technology partner? Does bKash have a partner or
   platform programme that lets a merchant authorise Owletly **without sharing its API credentials** with us? If
   credentials must be configured, does the standard merchant agreement allow a merchant to give them to a technology
   partner, and what agreement would bKash need with Owletly?
2. Does Owletly itself need any registration, certification or security review with bKash (or a licence you know to be
   required) to integrate on merchants' behalf?

*Limits and fees*

3. What are the per-payment, daily and monthly limits for customer-to-merchant payments through the payment gateway, for
   each merchant category, including Personal Retail Accounts?
4. What are the fees (MDR and any fixed fees) per merchant category for Checkout, Tokenized Checkout, Auth & Capture,
   Subscription Payment and Direct Charge?

*Settlement, refunds and escrow*

5. When are payments settled (T+0, T+1 or other), and are settlement statements available through an API so that they
   can be reconciled automatically?
6. We understand refunds are possible within 60 days, up to 10 partial refunds, paid from the merchant's collection
   balance. Is this current? Can a duplicate payment be refunded in full through the API?
7. Does Bangladesh Bank's merchant acquiring and escrow guideline (PSD Circular 10, 2023) apply to payments made to our
   merchants, in particular a small advance (usually the delivery charge) on a cash-on-delivery order? Does bKash offer
   an escrow service for such advances, and could Auth & Capture (hold at order, capture at dispatch) be used instead?
   How long does an uncaptured hold last?

*API versions*

8. When will Tokenized Checkout v1.2.0-beta stop working? Should we certify against v2 (including Auth & Capture and the
   webhook), and how are webhook messages signed?

*Automatic renewals*

9. Can Subscription Payment or Direct Charge be enabled on Owletly's merchant account for monthly and yearly
   subscriptions? Please share eligibility, fees, maximum amounts, allowed cycles, the retry timeline and our duties to
   notify customers.
10. Each Owletly module is billed separately, so a customer's amount changes when they add or remove a module, and an
    upgrade is charged pro rata at once. Can a Direct Charge vary in amount (for example up to a ceiling the customer
    approves), or must every new amount be a new subscription?

*Branding*

11. What are your rules for the bKash logo, button text and placement, is there wording customers must see, and may our
    merchant display name be "Owletly"?

**Developer support**

We would be grateful for:

* **sandbox credentials** for Tokenized Checkout v2, Auth & Capture, refunds, Subscription Payment or Direct Charge, and the
  webhook;
* a **named integration contact** for technical questions;
* the **steps from sandbox to production**: documents, any acceptance or certification test, and the go-live checklist,
  both for Owletly's own merchant account and for a merchant who uses Owletly.

We will begin in the sandbox as soon as credentials arrive. Nothing goes live until bKash confirms it. We are happy to
meet online at a time that suits you.

Kind regards,

[SENDER NAME]
[TITLE], Lumetrix · Owletly team
[LUMETRIX LEGAL NAME] (ABN [ABN]), trading as Owletly
[SENDER EMAIL]@owletly.com · owletly.com · [PHONE WITH COUNTRY CODE]

---

## Why each question is there (do not send)

| # | Question | What waits on the answer | Source |
|---|---|---|---|
| 1 | Technology-partner integration of merchants' accounts | Flow B (shoppers paying merchants through Owletly pages) at all; shield advance fees on bKash. Credential-free authorisation, if bKash offers it, is preferable to merchants pasting API credentials into Owletly | research §3.8, §8 Q4; ADR-0021; D-587 |
| 2 | Registration or licence for Owletly | The highest legal risk: Payment and Settlement Systems Act 2024 s 4(2); Bangladesh Bank named 22 unlicensed payment platforms on 28 Sep 2026. bKash's answer is not a legal opinion but tells us what bKash requires | research §4.1, §8 Q1 |
| 3, 4 | Limits and fees | Settings `bkash.max_payment_minor`, `max_monthly_minor`, `fee_bps`, `fee_fixed_minor` (unset or placeholders today) | research §3.4, §3.5 |
| 5 | Settlement and statements API | NEW-12 (import settlement reports automatically) | research §3.5 |
| 6 | Refunds | P2-09 (refund duplicate payments from the receiving wallet); `bkash.refund_window_days` (60), `max_partial_refunds` (10) | research §3.6; billing.md §3.6 |
| 7 | Escrow and Auth & Capture | P1-09 (accepted: ask bKash about escrow); Digital Commerce Operation Guidelines 2021 `৩.২.১০`; the advance-fee rules in shield | research §4.3, §4.4, §5, §8 Q5 |
| 8 | API version and webhook signature | Adapter migration from v1.2.0-beta to v2 (research row R20); P3-13 (remove the old wallet code after the 60-day refund window) | research §3.7 |
| 9, 10 | Automatic renewals and variable amounts | The `recurring` capability (`pay_link_per_cycle` is the baseline); per-module billing and immediate pro-rata upgrades (P2-05, P2-09) do not fit a fixed-amount Subscription Payment | research §3.3; billing.md §3.2 |
| 11 | Branding and display name | B-01 (Owletly everywhere): if bKash shows the legal holder's name to payers, the patiHash name will appear on bKash's payment page | research §3.7, §8 Q7 |
