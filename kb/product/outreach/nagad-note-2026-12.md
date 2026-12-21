# Nagad: what P1-15 decided, and a short email to send

> Status: **Draft for the founders to send** · Owner: Founders (Lumetrix · Owletly team) · Created 2026-12-07 ·
> Drafted by engineering (outreach and legal drafting role, AI-assisted) · Not legal advice
>
> Founders' answer **P1-15** (2026-12-07): *"No, we will not use merchants' credentials as tech partner. We use our own
> merchant account to charge our users for our services."* Background: the founders said on 2 December that patiHash holds
> a Nagad merchant account (glossary, `Nagad`; questionnaire note on P1-15). Companion: [`bkash-email-2026-12.md`](bkash-email-2026-12.md).

## What the answer means

* **Nagad is used for one thing only: Owletly's own subscriptions.** Bangladeshi businesses may pay their Owletly invoice
  by Nagad into Owletly's own Nagad merchant account (Flow A, `billing`).
* **Owletly does not connect merchants' Nagad accounts.** No shopper pays a merchant by Nagad through an Owletly checkout
  or advance-fee page, and Owletly never asks for or stores a merchant's Nagad credentials.
* So we do **not** ask Nagad the technology-partner question that P1-15 offered. The letter asks only what Owletly needs
  as an ordinary Nagad merchant.

### Consequences outside this file (for engineering and the orchestrator; not changed here)

1. **Product defaults disagree with P1-15.** Nagad is built as a first-class shopper method next to bKash: adapter
   `payment.nagad`, a Bangladesh checkout method, and a shield advance-fee provider, on by default with placeholder fees,
   limits and refund window (glossary; questionnaire P1-15 recommendation). Under P1-15 the shopper side should be
   **off by default** (`payments.provider.nagad.enabled` off for Flow B, Nagad removed from the checkout methods and
   advance-fee providers), while `billing.provider.nagad.enabled` stays on.
2. **P2-10 (accepted "as recommended")** includes "bKash is listed first and Nagad second" and "Nagad refunds stay
   manual" for **advance fees**, which is Flow B. Under P1-15 that part no longer applies. The founders should confirm
   that P1-15 wins.
3. **The SSLCommerz card fallback (C-03, accepted)** shows bKash and Nagad on SSLCommerz pages when the direct wallets
   are off. That is the merchant's own SSLCommerz store, not Owletly using the merchant's Nagad credentials, so P1-15 does
   not forbid it; research question Q22 (whether Nagad accepts it) still applies.
4. The legal drafts in [`legal/drafts/`](../../legal/drafts/README.md) are written to P1-15: Nagad appears only as a way to
   pay Owletly.

<!--
SENDER CHECK (internal note, delete before sending).
The Nagad merchant account is held by patiHash (founders, 2 December). Nagad discusses an account only with its holder,
so this email must come from, or copy, patiHash's authorised signatory. B-01 keeps patiHash out of public view; Nagad's
merchant relationship is not public, so naming the holder to Nagad is consistent with B-01.
If the account is not actually open yet, say so instead: opening one takes about 4 to 12 weeks and needs the BIN
(Finance Act 2026; research §3.1) (questionnaire P1-15 recommendation).
-->

---

**To:** [NAGAD RELATIONSHIP MANAGER] <[EMAIL]>
**Cc:** [SECOND FOUNDER]
**Subject:** Merchant account [NAGAD MERCHANT ACCOUNT NUMBER OR NAME]: terms for subscription collection and API access

Dear [NAME],

We hold Nagad merchant account [ACCOUNT NAME / NUMBER] in the name of [ACCOUNT HOLDER LEGAL NAME]. We would like to use it
to collect subscription payments from Bangladeshi businesses for our software, Owletly (owletly.com). Customers would pay
their own invoices; we do not collect money for anyone else, and we do not connect other merchants' Nagad accounts.

Could you please confirm in writing:

1. the **fees** for online payments into our account, and the **limits** per payment, per day and per month;
2. **settlement** timing and the statements or reports available to us;
3. how **refunds** work (for example when a customer pays the same invoice twice), the time window, and whether an API is
   available or refunds are made from the merchant panel;
4. whether our account category may be used for **recurring subscription** payments, and whether Nagad offers automatic
   debits for them;
5. the **API documentation and sandbox credentials** for the online payment gateway, and the steps to go live;
6. any **branding rules** or wording customers must see on our payment page.

We would be glad to meet online at a time that suits you.

Kind regards,

[SENDER NAME]
[TITLE], Owletly team
[ACCOUNT HOLDER LEGAL NAME] · [LUMETRIX LEGAL NAME] (ABN [ABN]), trading as Owletly
[SENDER EMAIL]@owletly.com · owletly.com · [PHONE WITH COUNTRY CODE]

---

## What waits on the answers (do not send)

| # | Answer fills | Where |
|---|---|---|
| 1, 2 | `nagad.max_payment_minor`, fees, settlement assumptions; `verified_by_adviser` stays false until reviewed | billing.md §3.9; research §10 (Nagad not researched) |
| 3 | `nagad.refund_window_days` (0 = unknown today), the manual refund procedure; P2-09 (refund duplicate payments to the paying wallet) | billing.md §3.6 |
| 4 | Whether Nagad renewals stay one pay link per cycle | billing.md §3.2 |
| 5 | The sandbox run each rail needs before live money (runbooks/payments.md §9) | Q-2 |
| 6 | The subscription payment page copy | billing |
