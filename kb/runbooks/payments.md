# Runbook — Payments and billing (bKash, Nagad, Stripe, subscriptions)

> Status: **Living** · Owner: Ops with the `payments` and `billing` module teams · Created 2026-12-02 · Design:
> [ADR-0021](../adr/0021-payment-providers.md) (accepted 2026-12-01), [ADR-0019](../adr/0019-country-packs.md), [ADR-0012](../adr/0012-integration-ports-and-simulators.md),
> D-057 (pull-to-verify), D-064 (kill switches) · Modules: [`payments`](../architecture/modules/payments.md) (Flow B),
> [`billing`](../architecture/modules/billing.md) (Flow A) · Provider research (SSLCommerz; Stripe and Bangladeshi cardholders): [`architecture/integrations/`](../architecture/integrations/README.md) · Flows: [`overview.md`](../architecture/overview.md) §6.5, §6.6, §10.7 · Tax per market, rate changes, new countries and filing support: [`tax.md`](tax.md) ([ADR-0022](../adr/0022-tax-per-market-country-locked.md))
>
> **Read first: nothing here moves real money today.** Everything runs in simulator mode, or against test-mode / sandbox credentials once someone supplies them.
> No run against bKash's or SSLCommerz's sandbox or Stripe's test mode is recorded in the logbook, and every live rail is blocked on the ADR-0021 counsel items. Sections 3, 4 and 9
> are the procedures for the day those gates open; they are written so that the sandbox run itself (section 9) produces the evidence the gate asks for.

Contents: 1 The model in one page · 2 Simulator and the TEST page · 3 Enable bKash for a Bangladesh merchant (3.1 Nagad, 3.2 if bKash or Nagad rejects us — the card contingency, 3.3 operator procedure: bKash or Nagad rejects Owletly) · 4 Connect Stripe for an international merchant ·
5 Test versus live · 6 Webhook endpoints, secrets and rotation · 7 Day-to-day operations (reconciliation, refunds, disputes, settlements; 7.1 advance fees) ·
8 Kill flags and kill switches · 9 Sandbox run (the live gate) · 10 Billing: dunning, suspension, reactivation, manual reconciliation (10.1 tax on Owletly's invoices, 10.2 revenue by settlement account and holder, 10.3 bKash rules, 10.4 Nagad, 10.5 card contingency for Owletly's subscription, 10.6 refunds, module changes and month-end rates, 10.7 action tokens: tiers, rollover, pack refunds) ·
11 Health, metrics and troubleshooting · 12 Limitations

---

## 1. The model in one page

| | Flow B — a shopper pays the merchant | Flow A — a merchant pays Owletly |
|---|---|---|
| Module | `payments` (core tier, tenant-scoped) | `billing` (platform tier, always on) |
| Money goes to | the **merchant's own** account: its bKash merchant account (Bangladesh; Nagad is not a shopper rail, D-1120, §3.1) or its **own full Stripe account** connected to the team's Connect platform (elsewhere; Standard-equivalent, never Express — D-587). Owletly never holds it and takes no cut (no application fee) | the **team's** accounts: the bKash and Nagad merchant accounts (the merchant chooses at pay time) or the Stripe account — every one a settlement account of **Lumetrix**, Owletly's sole owner and invoice issuer (D-1675, [ADR-0028](../adr/0028-lumetrix-sole-owner.md)). Owletly presents as one Owletly team; the legal name appears only as the issuer on invoices |
| Credentials | the merchant's (bKash app key, secret, user, password: tenant settings, masked; Nagad credentials saved before 2026-12-07 stay stored for that period's payments only, §3.1) or Stripe Connect (the merchant's `acct_…` plus the team's platform key, global settings) | the team's platform credentials (global settings only, ops-managed, masked) |
| Rail chosen by | the tenant's **country pack**: `BD` → bKash, enabled by default (Nagad only from 2026-12-02 to 2026-12-07, §3.1; cash on delivery stays the default; **no cards for Bangladeshi shoppers unless the dormant card contingency is switched on**, section 3.2); every other country → Stripe | the pack's billing rail: `BD` → an invoice and pay link per cycle in BDT, paid by bKash or Nagad (`owletly_managed`); other countries → Stripe Billing in USD or AUD (`provider_managed`) |
| Never accepted on | a client redirect: an attempt is paid only after a verified webhook or a server-side pull with matching amount and currency | the same rule |
| Posted to books | by event: Dr provider clearing / Cr customer advances; refunds, chargebacks and payouts reverse or settle it | not at all: Owletly's own revenue is not booked in a tenant's books |

Card data never reaches Owletly (SAQ A): card entry happens on Stripe-hosted pages. Owletly stores provider ids and, for display, brand, last four digits and expiry.

Where things are: console **Payments** (`/payments`, tabs Transactions, Providers, Settlements, Disputes) and **Plan & billing** (`/billing`); ops → **Modules → payments / billing**
(settings, flags, actions, health), ops → **Tenants → a tenant** (subscription and payment providers), ops → **Overview** (billing counts and MRR). Public endpoints:
`/public/v1/payments/…`, `/public/v1/billing/…`; provider webhooks: `/hooks/payments/…`, `/hooks/billing/…` (section 6).

## 2. Simulator and the TEST page

`OWLETLY_INTEGRATIONS_MODE=simulator` (the default in dev, CI-style test runs and staging) resolves every payment provider name to the `payment` simulator. It mimics the provider it
stands in for (a `bkash` instance has bKash's capabilities: no authorise / capture, unsigned callbacks, execute-after-approval; a `stripe` instance has Stripe's:
recurring, Connect accounts, settlements). No outbound call is possible.

* **The hosted page is the checkout app's TEST page**, `<OWLETLY_PUBLIC_BASE_URL>/pay/sim/<token>` (dev: `http://localhost:5175/pay/sim/…`), clearly labelled TEST, with **Approve**, **Decline** and
  **Cancel** buttons. The same page serves shopper payments, Owletly subscription invoices and Stripe Connect onboarding. Outside simulator mode the page API answers 404.
* The buttons make the simulator deliver **signed webhooks** (`X-Owletly-Signature`, key derived from `OWLETLY_LINK_SECRET`) to `POST /hooks/payments/simulator` or
  `/hooks/billing/simulator` on the server itself, so the verify → persist → pull path is the one real providers use.
* The console and ops show a **TEST** badge wherever a provider's mode is not `live`.
* **State survives a core restart** when `OWLETLY_SIM_STATE_DIR` is set (dev default `tmp/commerce-sim`; the alpha's `sim_state` volume; never in live mode): each simulator
  keeps its sessions with their captures, refunds, disputes and payouts, the idempotency keys, customers, subscriptions with their renewal invoices, connected accounts and tax
  rates in `<dir>/payment/<provider>.json` (written on every change, atomically; the CLI may share the directory: each process re-reads the file only when another one replaced it, told by its inode number, which the last version read or written keeps reserved while that process holds it open, so a retrieve right after a write costs microseconds, BUG-0998). A refund of a payment captured before a deploy therefore
  works after it (BUG-0861, 2026-12-12: it failed with `not_found` and payments asked to refund by hand). **Retention** (BUG-0995, 2026-12-18): every session is dropped once nothing has happened to
  it for a while, with its TEST page token, idempotency keys and refunds: **30 days** after it is over (failed, expired or open past its expiry, voided, refunded in full and,
  where the provider pays out, paid out), **180 days** while it still holds money (captured, partially refunded, disputed, a refund pending or not yet paid out; past bKash's
  60-day refund window and the card networks' usual 120-day chargeback window). An **authorisation** nobody captures (bKash: executes) is **voided after 7 days** (`payment.voided`;
  a later capture is refused), like Stripe's uncaptured PaymentIntents and bKash's uncaptured holds. A retrieve or refund of a dropped session answers `not_found`, its old TEST
  page link 404; reusing its idempotency key makes a new session with the same id (ids derive from the key). Customers, subscriptions with their invoices, connected accounts,
  payouts, tax rates and Connect OAuth codes stay (one per workspace or per test payout); `owletly dev prune-e2e` drops those of the E2E workspaces it deletes ([e2e runbook](e2e.md) §3). **Emptying the directory** under a running core (alpha graduation, a dev reset) is
  taken as a purge (BUG-0997): the core locks the new lock file and drops its copy instead of writing it back. Not kept: the webhook delivery log, injected failures and the payer's
  name and phone number (only the last four digits the TEST method shows). Without a state directory everything lives in memory; tokens are self-describing, so an open
  session's TEST page still works after a restart, but nothing else of an old attempt does. A **connected (Stripe Connect) account** the simulator lost (no state directory, or an emptied one) is
  restored from the workspace's `provider_accounts` row by the next status pull, hourly `payments.refresh_connect` or Connect Stripe (BUG-0493: they failed with `not_found` every hour). A row recorded in test or live mode is a real Stripe account and is never copied into the simulator:
  its status pull answers 409 `account_other_environment` (also its `last_error`; the hourly refresh skips it quietly and Stripe shows `reconnect_required`), and **connect** replaces it with a simulated
  account (audit `payments.provider.account_replaced`, reason `account_other_environment`); a simulated account left in a deployment that runs Stripe is treated the same way (no charge on it, no
  call to Stripe for it) and replaced on the next connect.

Demo flows (dev stack with the demo tenant "Dhaka Threads Ltd.", [root README](../../README.md) shows the commands): (1) a shopper opens a checkout link, chooses bKash, lands on the TEST page, approves →
the order is confirmed and paid, books shows Dr bKash merchant wallet / Cr customer advances; (2) staff refund the payment in the console → refund event, books reverse; (3) the owner opens **Plan & billing**,
chooses a plan, pays the invoice on the TEST page → plan active; (4) ops runs `billing.run_dunning` with `as_of` in the future on a tenant with an unpaid invoice to watch reminders, grace and suspension
(`as_of` is refused in production).

## 3. Enable bKash for a Bangladesh merchant (Flow B)

Preconditions: the workspace's country is `BD` (set at sign-up or when ops created the tenant); the merchant has its **own bKash merchant account** with tokenized-checkout credentials.
A workspace in another country gets 422 `provider_unavailable` for bKash by design.

1. **Merchant (owner or admin; permission `payments.manage`)**: console → **Payments → Providers → bKash → "bKash merchant credentials"**, enter `app_key`, `app_secret`, `username`, `password` and the
   environment (`test` for the sandbox; the dialog says live payments are switched on by Owletly after the go-live checks, section 5). They are write-only settings: every later read shows `••••••••1234`. API: `PUT /v1/payments/settings`
   with `{"credentials": {"bkash": {"app_key": "…", "app_secret": "…", "username": "…", "password": "…", "mode": "test"}}}`; sending a masked placeholder back keeps the stored secret, `null` drops an
   override. `credentials.bkash.base_url` is operator-only (ops sets it for a fake or proxy; production uses bKash's endpoints).
2. **Enable**: the switch **"Take bKash payments at checkout"**, i.e. `POST /v1/payments/providers/bkash/enable`. It writes `providers_enabled` (validated against the pack) and creates the provider account row; event `payments.provider.connected`.
3. **Check readiness**: `GET /v1/payments/providers` → bkash `ready: true`, `reason: ""`. Otherwise `reason` is the first failing of the table in section 11.
4. **Make it visible at checkout**: the store's checkout `payment_methods` setting contains `bkash` (default `["cod","bkash","card"]`, filtered by the pack, so a Bangladesh store never shows a card). Cash on
   delivery stays the default choice. Optionally set `statement_descriptor` ("Business name shown to shoppers", up to 22 characters; today it labels Owletly's payment page only and is not sent to Stripe) and `attempt_ttl_minutes` ("Payment link stays open for", 5 to 1440, default 30).
5. **Test it**: in `test` mode pay a small order through the bKash sandbox wallet and watch **Payments → Transactions** (status `captured`, fee, net) and the order's **paid** state. Record the run (section 9).

How a bKash payment ends: bKash redirects the shopper to `/public/v1/payments/return/{token}` (the callback URL Owletly passed when creating the payment) with an **unsigned** `paymentID` and `status`; Owletly treats
that as a hint, **executes** the payment (bKash's two-step flow) and queries it, and marks the attempt paid only when status, amount and currency match. A payment bKash shows as approved but Owletly
never executed (attempt expired or cancelled first) is not taken; if money moved after Owletly closed the attempt, the row is flagged `late_capture` and appears in module health. Confirm with bKash at onboarding
whether the callback host must be allow-listed (an open onboarding item, ADR-0021 counsel item 3).

To stop: `POST /v1/payments/providers/bkash/disable` (the merchant) or the kill flag (section 8, operators).

**bKash API version (operators, BUG-0501).** Owletly speaks bKash tokenized checkout v1.2.0-beta by default. API v2 (Auth &
Capture, Void of a hold, Refund Status, the signed IPN) is built from bKash's public documentation and is a **preview**
until its sandbox run ([accounts-and-secrets](accounts-and-secrets.md) §4.9.1): do not switch real workspaces before.
To switch: ops console → module **payments** → Settings, `credentials.bkash.api_version` = `v2` on the global layer (every
workspace) or one workspace's layer (`v1.2.0-beta` there keeps that workspace on v1 while the platform moves; deleting the
workspace's value makes it follow the global layer). A merchant cannot change it, nor drop the workspace's own value (403
`setting_operator_only`); the console's bKash credentials dialog says which API is in use and, for v2, that it is not yet
validated. The switch applies to **new payments only**: every payment keeps the API it was made on (recorded on the
attempt) and is executed, pulled and refunded through it, so switching (either way) is safe with payments open or still
to refund. An endpoint override (`base_url`) written for one API also serves the other on the same host. In simulator
mode the same setting selects the simulator's v2 behaviour. Billing (Owletly's own invoices) has no such setting and stays
on v1.2.0-beta (2026-12-19). Payments behave as before for the shopper and the merchant (a sale is executed on the payer's
approval); what changes is that a refund whose answer was lost is first looked up in bKash's Refund Status (found →
recorded as succeeded; not found, or Refund Status unreadable before the refund → still handed to the merchant,
BUG-1002), and a refund above bKash's `maxRefundableAmount` (a coupon paid part of the payment) is refused with that
amount before anything is sent.

**bKash Instant Payment Notification (IPN, optional).** bKash pushes completed wallet payments through AWS SNS. The merchant
(or ops for it) asks bKash's support to set IPN up for the wallet with the listener URL shown in the credentials dialog
(`credentials.bkash.ipn_url`, `…/hooks/payments/bkash/ipn/<workspace id>`) and enters the SNS topic ARN bKash gives
(`credentials.bkash.ipn_topic_arn`, e.g. `arn:aws:sns:ap-southeast-1:…:bpt_01…`), in either order. bKash's setup sends SNS's
one-time subscription confirmation: when the topic is already saved, Owletly confirms it at once; when it is not (or a
different topic is saved), Owletly verifies the SNS signature, **holds** the confirmation and confirms it when the
merchant saves that topic in the dialog. The dialog says where it stands (`credentials.bkash.ipn_subscription`):
*held* (save the topic bKash gave, within two days), *other topic* (the confirmation names another topic than the saved
one: check it), *waiting for the confirmation* (topic saved, nothing came: ask bKash's support to send the subscription
confirmation again), *confirmed*, *failed* (saving again retries) or *expired* (older than SNS's two days: ask bKash to
send it again). Only messages SNS signed for the saved topic are accepted (others: 401; any message but a subscription
confirmation without a saved topic: 404), and each completed payment is still pulled from bKash before anything changes
(D-057). A topic set by an operator in the ops settings editor is confirmed at the merchant's next save of the dialog.
For checkout payments IPN never replaces the callback: bKash reports only completed transactions, and a tokenized checkout
payment completes only once Owletly executes it after the payer's callback or return; IPN only shortens the wait when the
answer of Owletly's own execute call is lost, which the reconcile job's pull also finds. Empty the topic to turn it off.

### 3.1 Nagad: Owletly's own subscriptions only (D-1120) — not a shopper rail

Founders' decision of 2026-12-07 (**D-1120**, rewritten here 2026-12-22, beta plan A7): **Nagad collects Owletly's own subscription invoices only** — billing's Flow A on the Lumetrix Nagad merchant
account (`OWLETLY_NAGAD_*` in the server `.env`, D-1675 / D-1676; [accounts-and-secrets §4.9](accounts-and-secrets.md)), the payer choosing bKash or Nagad at pay time (§10). **Shoppers never pay a merchant by
Nagad**: the Bangladesh country pack offers **bKash** at checkout and on shield's advance page (plus SSLCommerz cards under the contingency of §3.2); `nagad` is not in `providers_enabled`'s choices, not a
checkout `payment_method`, and `payments.open_live_rail` refuses it as a live rail. Nagad was a first-class Flow B provider from 2026-12-02 to 2026-12-07 only (migration `payments/0006` took it out of
workspaces' lists; billing's Nagad how-to is §10).

What is left on the merchant side is **finishing what was started then**:

1. **Stored credentials**: a merchant's `credentials.nagad.*` saved before 2026-12-07 stay stored (masked on every read; `base_url` operator-only, R11) so the Nagad payments and manual refunds of that
   period can finish. The settings schema says so; new Nagad credentials are pointless and the console no longer asks for them.
2. **Check**: `GET /v1/payments/providers` does not list Nagad for new payments (`not_in_country_pack`); attempts made then still show their provider `nagad` and finish through the pull.
3. **How a Nagad payment of that period ends**: Nagad sends the shopper back with an **unsigned** `?payment_ref_id=&status=Success|Aborted`; Owletly only treats it as a hint and **verifies** the payment with Nagad
   (no execute step) before marking it paid (D-057). Declines and abandoned pages close the attempt (`failed` / `expired`).
4. **Refunds of those payments (no Nagad refund API)**: a refund of a Nagad payment (staff in Payments, or shield on a cancelled advance) is recorded as a **pending manual refund** — no money moves in Owletly yet. Refund
   the payer from the **Nagad merchant panel**, then confirm it in Owletly with Nagad's reference: Payments → the transaction → refund → *Confirm*, i.e. `POST /v1/payments/refunds/{id}/confirm
   {"external_ref": "<Nagad trx id>", "note": "…"}` (permission `payments.refund`). Only then does `payments.payment.refunded` follow (books posts the refund; shield closes the advance).
   If the refund will not be made: `POST /v1/payments/refunds/{id}/cancel {"reason": "…"}`. Watch pending manual refunds in Payments; they also show on the attempt (`refund_mode: manual`).
   A 409 `refund_not_manual_pending` on confirm or cancel means the refund is no longer pending, for example a colleague cancelled it while you confirmed (the message says its state; nothing was recorded for your request, BUG-0547): reload it. If it was cancelled but the money did leave Nagad, **do not refund the payer again in the Nagad panel**: record a new refund of the same amount in Owletly (Nagad has no refund API, so it is a pending manual refund and no money moves), then confirm it with the same Nagad reference.
5. **Owletly's own Nagad collection** (Flow A): billing's rail, §10 — `billing.provider.nagad.enabled`, the Lumetrix account's credentials from the server `.env`, refunds of Owletly invoices made in
   the Nagad merchant panel and recorded in billing. Its sandbox run (beta plan A9 "Nagad Flow A") is open: none is recorded in [`sandbox-runs.md`](../logbook/sandbox-runs.md) yet.

Nagad's merchant terms, fees, limits and refund rules were **not researched yet** ([`bangladesh-payments-and-bkash.md`](../legal/bangladesh-payments-and-bkash.md) §10): treat every Nagad rule in
Owletly as configuration, not a settled fact, and confirm with Nagad before Owletly's own collection goes live.

### 3.2 If bKash or Nagad rejects us — the card contingency (shopper side, Flow B; dormant since 2026-12-03)

Founders, 2026-12-03 (D-585 / D-586): bKash and Nagad stay the Bangladesh rails. **If either rejects Owletly**, operators switch it off and Bangladeshi shoppers pay by **Visa / Mastercard
through SSLCommerz on the merchant's own store** — a local gateway, because Stripe cannot onboard Bangladesh-registered merchants. Everything is built and **dormant**: until an operator
switches `payments.bd_card_contingency` on, nothing changes for anyone (SSLCommerz is listed for Bangladeshi workspaces as unavailable with reason `contingency_off`; other countries never see it).
Research: [`sslcommerz.md`](../architecture/integrations/sslcommerz.md). The subscription side (merchants paying Owletly by card through Stripe Billing) is a separate switch in billing.

**Owletly's role does not change** (founders, 2026-12-03, binding): the shopper pays the **business owner** on SSLCommerz's page under the owner's own store and Merchant Enrollment Form;
SSLCommerz settles to the owner's own bank account. Owletly never receives, holds or forwards the money and takes no cut (no application fee exists on this rail); it creates the session with the
owner's credentials, verifies the result, records it and refunds on the owner's instruction. The checkout and advance pages say so ("You pay the shop directly on SSLCommerz's secure page").

1. **Decide and kill the rejected wallet.** The rejected provider's kill flag off, globally: `payments.provider.bkash.enabled` and/or `payments.provider.nagad.enabled` (ops → payments →
   Flags; section 8). New payments with it stop at once (503 `provider_disabled`); payments already started finish and stay refundable. Open an incident if shoppers are mid-payment.
2. **Switch the contingency on.** ops → payments → Flags → `payments.bd_card_contingency` → `true`, globally (every Bangladeshi workspace) or for one workspace (a pilot). It is audited like every
   flag. Check: payments health shows `bd_card_contingency: true`; `GET /v1/payments/providers` for a Bangladeshi workspace shows `sslcommerz` `available: true` (reason `disabled_for_tenant` until
   the merchant enables it). Live money additionally needs `payments.live_mode` **and** counsel's answers (Bangladesh Bank rules, legal §8, decision report P1-16) — keep it off until then.
3. **Each merchant applies to SSLCommerz itself** (Owletly cannot apply for it: the merchant signs its own Merchant Enrollment Form, provides its trade licence / NID / DBID and pays SSLCommerz's
   fees — published: ৳ 25,500 one-time setup, 2.5 % per transaction, 3.5 % Amex; research §3, §9). Sandbox credentials are self-service at `developer.sslcommerz.com/registration/`.
4. **The merchant connects its store** (`payments.manage`): Payments → Providers → SSLCommerz → `store_id`, `store_passwd` (masked on every read), `mode` (`test` = sandbox), `channels`
   (`auto`, default: cards only while Owletly's direct bKash still works for the workspace, every channel of the store — cards **and** the wallets SSLCommerz carries — once bKash is off; Nagad
   does not count, it is not a shopper rail (D-1120, §3.1); `cards`; `all`).
   API: `PUT /v1/payments/settings {"credentials": {"sslcommerz": {…}}}` then `POST /v1/payments/providers/sslcommerz/enable`. `credentials.sslcommerz.base_url` is **operator-only**, and the adapter
   refuses a `base_url` on the sandbox host in `live` mode (and on the live host in `test` mode), so remove a sandbox override before the merchant goes
   live (the provider shows not ready otherwise). While the contingency is off these writes answer 422 `provider_unavailable` (reason `contingency_off`).
5. **SSLCommerz side** (the merchant, in its SSLCommerz panel): IPN listener `https://<core>/hooks/payments/sslcommerz` (Owletly also sends it per session), and for live refunds **Owletly's public egress IP
   registered** with SSLCommerz (research Q-S7). Owletly's success / fail / cancel URLs are its own return links (they accept SSLCommerz's form POST).
   **The shop's pages must carry what SSLCommerz's website review lists** (BUG-0600, 2026-12-19; checkout.md §3.7): the merchant fills
   Checkout links → **Shop details and policies** (`/checkout/shop`): legal name, business address, phone, e-mail, the trade licence (or TIN, BIN, …)
   number, and its terms, refund and return, privacy and delivery policies (its own text, or a plain template whose `[[blanks]]` it fills and whose
   review it confirms). `GET /v1/checkout/shop` → `complete: true` when every checklist item is there. **Until then neither the checkout page nor the
   advance-fee page offers the card** (bKash and cash on delivery are unaffected); shoppers paying online tick an unchecked box agreeing to the terms,
   refund and privacy policies, recorded with the order (`GET /v1/checkout/links/{id}` → `consents`; on the advance page before shield's pay, which
   answers 422 `consent_required` without it). "Merchant says the card is missing at checkout or on the advance page" → check `complete` first; a
   card order paid again after a decline (its status page's "Try paying again") also fails `provider_unavailable` while it is not. A shopper
   told "the shop has just updated its policies" saw the merchant republish one while the page was open (409 `policies_changed`): ticking the box again
   is enough.
6. **Check end to end** (sandbox, or the simulator's TEST page in dev): `GET /v1/payments/providers` → `sslcommerz` available, enabled, ready, methods `[card]`, `refund_mode: api`. The checkout
   pay-first page shows **Pay now by card (Visa / Mastercard)** after cash on delivery and the wallets (only if the store's checkout `payment_methods` include `card` — the default list does;
   a store whose own list leaves it out keeps its choice — and the shop's setup checklist is complete, step 5), and shield's advance page shows **Card (Visa / Mastercard)** next to the wallets still on (also only once the checklist is complete). Pay 10.00 BDT or more (SSLCommerz refuses
   less, so does Owletly before calling it).
7. **How a card payment ends**: SSLCommerz posts an IPN and sends the shopper back by form POST — both are **hints**. Owletly marks a payment paid only after querying SSLCommerz by `tran_id` and
   calling its Order Validation API with the merchant's credentials (tran_id, BDT and amount must match; D-057). A forged or mis-signed IPN answers 401; a mismatching validation changes nothing
   (`payments_amount_mismatch_total`). SSLCommerz's fee (amount − `store_amount`) is recorded on the payment and posted by books at capture (Dr 6310 / Cr 1155).
8. **Refunds**: Payments → the payment → refund (partial allowed), or shield's automatic refund of a cancelled order's advance. The refund is **pending** until SSLCommerz reports it `refunded`
   (the reconcile job asks every 5 minutes; the customer receives it in 5–7 working days); only then `payments.payment.refunded` follows. `cancelled` at SSLCommerz = the refund failed: refund again
   or from the SSLCommerz panel. If SSLCommerz accepted a refund but its answer was lost (a retry answers `processing` with no
   `refund_ref_id`, so the refund can never be polled), the refund turns into a **manual** refund waiting for the merchant
   (audit `payments.refund.manual_required`): find it in the SSLCommerz merchant panel and confirm it in Owletly with
   SSLCommerz's refund reference (`POST /v1/payments/refunds/{id}/confirm`), or cancel it when SSLCommerz shows none.
   A 409 `refund_not_manual_pending` on that confirm or cancel means the refund is no longer pending, for example a colleague cancelled it while you confirmed (the message says
   its state; nothing was recorded for your request, BUG-0547): reload it. If it was cancelled but the SSLCommerz panel shows the refund made, **do not refund again,
   neither in the SSLCommerz panel nor in Owletly**: a new refund in Owletly goes to SSLCommerz's refund API and could refund the payer twice. Owletly cannot yet record a card refund made
   outside it, so note SSLCommerz's refund reference and open an incident ([`incident-response.md`](incident-response.md)); until it is recorded the payment shows unrefunded and books has not posted the refund.
   Chargebacks and payouts are handled in the SSLCommerz merchant panel (no API): books reconciles 1155 against the bank deposit.
9. **Stop again** (bKash / Nagad back, or a problem): `payments.bd_card_contingency` → `false` (or `payments.provider.sslcommerz.enabled` → `false` to stop card payments but keep the setup).
   New card payments stop at once; started ones finish and stay refundable. Re-enable the wallets' kill flags.

Open questions before live use (research §15): SSLCommerz's consent to a software provider operating the merchant's store (Q-S1), whether Owletly-hosted pages satisfy its website review (Q-S2;
the pages now show the merchant's details, policies and a consent box from its settings, BUG-0600, so the question is whether SSLCommerz accepts them as the merchant's site),
settlement and proof of delivery (Q-S3), shoppers without e-mail (Q-S4), the Nagad channel key (Q-S5), refund window / duplicate rule / IPN retries (Q-S6), refund IP registration (Q-S7).

### 3.3 Operator procedure: bKash or Nagad rejects Owletly

Founders, 2026-12-03 (D-585 / D-586): if bKash or Nagad rejects Owletly, operators switch it off from the ops console and Owletly runs on Visa / Mastercard —
for shoppers through each merchant's **own** SSLCommerz store (section 3.2) and for merchants' Owletly subscriptions through Stripe on the team's account
held by Lumetrix (section 10.5). Both are built and **dormant**: nothing changes until an operator switches them on.

**Owletly's role does not change** (founders, binding): Owletly is the business owners' dashboard. A shopper always pays the business owner's own provider
account under the owner's own agreement; Owletly never takes, holds, routes or forwards that money and takes no cut. Owletly's own revenue is only the business
owners' subscriptions — the subscription side below is the owner paying **Owletly**, never a shopper payment.

**The panel.** ops → **Payments → Bangladesh contingency** (`GET /ops/v1/payments/contingency`, permission `ops.flag.read`, so read-only operators see it
too; add `?tenant_id=<id>&reason=<why>` for one workspace — an audited read). It lists every switch involved (wallet kill flags on both sides, both
contingency switches, SSLCommerz's kill flag, both live-mode flags, `billing.suspend_on_nonpayment`) with its global value, per-workspace overrides and,
for one workspace, its effective value; `engaged` summarises what is in force; `counsel` shows the gate and its **warning**; `billing` shows the card
currency, issuer, holder, the readiness of the team's bKash / Nagad / Stripe accounts and how many workspaces are on the card rail; the workspace view shows
its subscription (`on_card_rail`) and its shopper-side providers with the readiness of the merchant's own credentials. The panel changes nothing: every
switch below is a flag write (`PUT /ops/v1/flags/{key}` with a `reason`), audited like every flag.

| # | Do | Effect |
|---|---|---|
| 1 | **Kill the rejected wallet on both sides**: `payments.provider.bkash.enabled` → `false` (shoppers) and `billing.provider.bkash.enabled` → `false` (Owletly's own invoices); for Nagad the `…nagad…` pair | new payments with it stop at once (503 `provider_disabled`); payments already started finish and stay refundable; the other wallet keeps working. Open an incident if people are mid-payment |
| 2 | **If both wallets are off**: `billing.suspend_on_nonpayment` → `false` until merchants have moved | merchants cannot pay Owletly's BDT invoices by wallet any more; with suspension off, dunning stops at `grace` instead of suspending them |
| 3 | **Shopper side**: `payments.bd_card_contingency` → `true` (globally, or per workspace for a pilot) | Bangladeshi merchants may connect their **own** SSLCommerz store; then section 3.2 steps 3–8 |
| 4 | **Subscription side**: `billing.bd_card_contingency` → `true` (globally or per workspace) | Bangladeshi merchants may pay their Owletly subscription by card through Stripe (section 10.5). **In live mode** this write answers 422 `counsel_not_cleared` with the counsel warning (logged, audited `ops.flag.refused`) until counsel's clearance is recorded: billing → Settings → global → `bd_card_contingency_counsel_cleared: true` **with a reason** naming counsel's written advice (refused without one); then repeat the switch. Test and simulator modes need no clearance |
| 5 | **Check** | the panel's `engaged`; billing health `bd_card_contingency`; payments health `bd_card_contingency`; for a pilot workspace the panel with `?tenant_id=`: its switches effective, its SSLCommerz provider (`ready` once its store is connected), its subscription |

**What merchants (business owners) see** once both sides are on (bKash killed, Nagad still on for Owletly's own invoices, for example):

* **Their shoppers**: the checkout pay-first page and shield's advance page no longer offer bKash; they offer cash on delivery and, once the merchant connected its store,
  **Card (Visa / Mastercard)** — "You pay the shop directly on SSLCommerz's secure page" (the shop is the seller; the money goes to the shop's own store). Never Nagad: it is not a shopper rail (D-1120, §3.1).
* **Billing page** (`GET /v1/billing/subscription`): the pay buttons for BDT invoices show **Nagad** only (bKash killed); a new `card_contingency` block offers
  **"Pay by card (Visa / Mastercard)"** with the notice: the subscription then renews automatically on the card in **USD** and its invoices come from
  `Lumetrix · Owletly team`, the public issuer of the BDT invoices too since B-01 (D-1218), so it names no other; the card must be enabled for international online payments; the bank's own charges and Bangladesh Bank
  limits apply. Plans show the card price next to the BDT price (`plans[].card`). Paying by card asks for the business details first (business status and **BIN**;
  otherwise 422 `tax_review_required` / `tax_profile_required`). A merchant whose BDT invoice is overdue can pay by card at once: the card subscription supersedes
  the BDT invoice (voided `superseded_by_card`) and ends dunning. (The screens exist: console **Plan & billing** shows "Or pay by card (Visa / Mastercard)" with the notice in English and Bangla, **Payments → Providers** shows SSLCommerz while it is switched on, and ops has **Payments → Bangladesh contingency**.)
* **Nothing changes for workspaces outside Bangladesh.**

**Stop again** (the wallet is back, or a problem): set the contingency switches back to `false` and the wallets' kill flags back to `true` (and
`billing.suspend_on_nonpayment` back to `true`). New card payments and card purchases stop at once; card payments already started finish; **running card
subscriptions continue** until the merchant cancels (the plan ends with its paid period and the workspace returns to bKash / Nagad automatically) — what
to do with them on switch-off is an open founders' question (Q-F2).

### 3.4 Override one workspace's payment providers (operator override, since 2026-12-18)

ADR-0021 §3 says "ops can override per tenant". Built as the founders' default of 2026-12-18 (BUG-0481, for their review): an operator may change which
payment providers **one workspace** may use, **only within what its country pack offers now**. An override narrows the pack, it never widens it:

* never a provider the country does not offer: no Stripe and no cards for a Bangladeshi workspace outside the counsel-gated card contingency (D-585 / D-586),
  never bKash outside Bangladesh, never Nagad for shoppers (D-1120: Nagad collects Owletly's own subscriptions only). The payments module refuses such a
  provider with 422 `provider_unavailable` (reason `not_in_country_pack`, or `contingency_off` for SSLCommerz while `payments.bd_card_contingency` is off);
* so in practice: **withhold** a provider from one merchant (an empty list = cash on delivery only), **keep one workspace out of** an engaged card contingency
  (keep `bkash` only), or **leave cards only** while the contingency is on (keep `sslcommerz` only, e.g. bKash rejected that one merchant);
* no override exists by default; none is ever set automatically.

**Set or change**: ops → Tenants → the workspace → **Payment providers** card → **Operator override** → **Override** (or **Change**): tick the providers the
workspace keeps (only the pack's are listed), write the **reason** (3 to 500 characters, required) and confirm. It runs the payments action
`payments.set_provider_override {providers, reason}` (tenant scope). **The workspace's owners read the reason** on their **Payments → Providers** page ("bKash is
paused for your shop", the reason and the date; the operator is never named), so write it for them. **Clear**: the same card → **Clear**, with a reason
(`payments.clear_provider_override {reason}`): the country pack decides again.

**What it does**: a withheld provider is listed unavailable with reason **`operator_override`** (console, ops, the all-tenants integrations matrix, checkout's
choices), new payments by it are refused with 422 `provider_unavailable` (reason `operator_override`), the merchant cannot enable it, a withheld Stripe can
be neither connected nor linked (same 422; a link the merchant started before comes back "Stripe is not open to your shop right now", audit
`payments.provider.link_refused` with the reason), and its bKash / SSLCommerz account row shows disabled (event `payments.provider.disconnected`, reason
`operator_override`). A Stripe account already connected stays connected. Payments already started on it **still finish**
(webhooks, pulls, refunds). The merchant's own enablement (`providers_enabled`) is left as it was, and what the merchant switches on or off meanwhile
starts from it (a never-set list counts as the pack's defaults, bKash included), so clearing the override restores exactly what the merchant had chosen. With the contingency switched off, a stored `sslcommerz` is simply not offered (the switch still decides); with it on, a workspace whose
override keeps only `bkash` does not see SSLCommerz. SSLCommerz's `channels: auto` treats a withheld bKash like a switched-off one (every channel of the store).

**Audit**: `payments.provider_override.set` (before / after: providers kept, withheld, the pack's allowed set, the reason, who and when) and
`payments.provider_override.cleared` (the override removed and the reason), besides ops' own action audit row (`payments.set_provider_override`,
with the reason). One row per workspace in `payments.provider_overrides` (RLS); clearing deletes it, the audit log keeps the history. If two operators
change one workspace at once, the second gets **409 `retry`**: reload the tenant page and decide again on what is stored now.

**Versus the other switches**: the per-tenant **kill flag** `payments.provider.<name>.enabled` stops new payments with 503 `provider_disabled` (an incident, a
broken setup: short-lived, not shown to the merchant with a reason); the **override** is a deliberate, explained per-merchant decision that also changes what
the merchant may enable. Changing a workspace's **country** (its pack) is still the only way to give it another country's rails.

## 4. Connect Stripe for an international merchant (Flow B) and set up the team's Stripe account (Flow A)

**One-time, on the Lumetrix Stripe account, in the server's `.env`** (D-1676, 2026-12-22; `deploy/prod/.env.example` §5.7): `OWLETLY_STRIPE_SECRET_KEY` (`sk_test_…` or a restricted `rk_test_…`;
the mode follows the key, `sk_live_` = live, still behind the flag `payments.live_mode`), `OWLETLY_STRIPE_PUBLISHABLE_KEY`, `OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET` (`whsec_…` of the Connect endpoint
below; without it Connect onboarding stays unavailable and payments' health says `platform_stripe_missing`) and `OWLETLY_STRIPE_WEBHOOK_SECRET` (the Billing endpoint's secret, Flow A); then
`gen-secrets.sh --check` and restart `core-api` / `core-worker`. What is not a credential stays a setting: payments global `stripe.api_version` (leave empty to use the pinned `2024-06-20`; if you set
it, create the endpoints with the same version, because event payloads are rendered in the endpoint's version), `stripe.base_url`, `stripe.connect_client_id`. Payments' `stripe.secret_key`,
`publishable_key`, `connect_webhook_secret` and `mode` settings were removed on 2026-12-22 (CRED-2: the schema refuses them, migration payments 0012 cleared stored values, the action
`payments.seal_credentials` is gone — the job of that name still seals merchants' own credentials); billing's `stripe.*` settings are billing's own matter. In Stripe's dashboard (test mode)
create:

| Endpoint | URL | Listen to | Secret goes to |
|---|---|---|---|
| Connect (Flow B) | `https://<core>/hooks/payments/stripe` | events on **connected accounts**: `checkout.session.completed`, `.async_payment_succeeded`, `.async_payment_failed`, `.expired`; `payment_intent.succeeded`, `.payment_failed`, `.amount_capturable_updated`, `.canceled`; `charge.refunded`; `charge.dispute.created`, `.closed`; `account.updated`; `payout.paid` | `OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET` (the only source since CRED-2, 2026-12-22: the payments setting is gone; comma separated during a rotation) |
| Billing (Flow A) | `https://<core>/hooks/billing/stripe` | events on the **account**: `checkout.session.completed`, `customer.subscription.created`, `.updated`, `.deleted`, `invoice.paid`, `invoice.payment_failed`, **`invoice.payment_action_required`** (since 2026-12-03: renewals waiting for 3-D Secure, section 10) | `OWLETLY_STRIPE_WEBHOOK_SECRET` (the variable is parsed and validated; billing still reads its sealed global `stripe.webhook_secret` until it overlays the hub — bug reported 2026-12-22, CRED-2 review; set both until then) |

The operator-only URLs the modules build links from need no setting on a deployment with `OWLETLY_PUBLIC_API_URL` and `OWLETLY_PUBLIC_BASE_URL` (since 2026-12-12, BUG-0464; they defaulted to localhost
before): left empty, payments `return_base_url` and billing `public_api_base_url` are owletly-core's public API origin (`OWLETLY_PUBLIC_API_URL`, required in production since 2026-12-28;
`http://localhost:<port>` in development), and payments `connect_return_url` (where merchants land after onboarding) and billing `console_billing_url` are the console's `/payments/providers` and
`/billing` on `OWLETLY_CONSOLE_URL` (else derived: `app.<domain>` of `OWLETLY_PUBLIC_BASE_URL`; `http://localhost:5173` in development). After the console moves, clear any of these set by hand
(one on another origin than `OWLETLY_CONSOLE_URL` degrades health: `stale_console_urls`; [deploy runbook](deploy.md) §1.7). Set them only to send people elsewhere; an operator's value wins (one left on localhost on a production deployment degrades the module's health: `unreachable_urls`). `platform_fee_bps` (payments, operator-only) **stays 0**: since 2026-12-03 it is capped at 0 by the settings schema (any other value is
refused, also from the ops console) and no application fee is ever computed or sent — Owletly takes no cut of buyer payments (D-587). In the Stripe dashboard, set the **platform profile** to a SaaS platform where
**Stripe handles pricing** for connected accounts (no per-account or per-payout platform fees) and confirm it in test mode during the sandbox run (section 9).

**Per merchant** (owner or admin, an international workspace, `payments.manage`):

1. console → **Payments → Providers → Stripe → connect**: `POST /v1/payments/providers/stripe/connect` creates (or reuses) the merchant's **own full Stripe account** — `POST /v1/accounts` with the platform key and
   the Standard controller properties `controller[losses][payments]=stripe`, `controller[fees][payer]=account`, `controller[requirement_collection]=stripe`, `controller[stripe_dashboard][type]=full` (no `type`;
   `card_payments` and `transfers` requested) — and returns an `onboarding_url` (a Stripe-hosted account link, `type=account_onboarding`, single use and short-lived; in simulator mode the TEST page) plus a
   `relationship` the console can show as is ("you hold your own full Stripe account and you are the seller … Owletly takes no cut"). The merchant completes Stripe's onboarding there (business details, identity, bank
   account: Stripe collects them, Owletly never does) and afterwards manages its account, payouts, refunds and disputes in its **own Stripe Dashboard** (`https://dashboard.stripe.com/`).
2. Stripe returns the merchant to `connect_return_url`; the console calls `GET /v1/payments/providers/stripe/status`, which **pulls** the account. `account.updated` webhooks and the hourly job
   `payments.refresh_connect` keep it current; ops can run the action `payments.sync_connect_account` for a tenant.
3. The provider is `ready` when the platform keys are present **and** the connected account has `charges_enabled` **and** is merchant-owned (Stripe reports the Standard controller values or `type=standard`). Until then
   `reason` is `platform_not_configured`, `onboarding_incomplete` or **`reconnect_required`**, and checkout offers no card (a store with no other method falls back to cash on delivery only where the pack allows it).
   `reconnect_required` means the stored account is not the merchant's own full Stripe account (for example an Express account created in testing before 2026-12-03: the platform would carry its losses, so
   Owletly never charges on it, whatever Stripe says about charges): the merchant clicks **Connect Stripe again** on the Stripe card (console → Payments → Providers; offered
   whatever Stripe says about charges, also for an account of the other environment, BUG-1004), which creates the merchant's own account in its place (audit `payments.provider.account_replaced`; the old
   account stays at Stripe, unused — close test ones in the Stripe dashboard). If Stripe ever answered account creation with another configuration, connect fails with 503 `account_not_merchant_owned` and nothing is
   stored: check the platform's Connect settings before retrying.
4. Enable: the switch **"Take card payments at checkout"**, i.e. `POST /v1/payments/providers/stripe/enable`. Disconnect: `DELETE /v1/payments/providers/stripe/connect` stops Owletly using the account (the account remains the merchant's at Stripe) and emits
   `payments.provider.disconnected`.

Charges are **direct charges on the merchant's account** (`Stripe-Account: acct_…`) with **no application fee**: the merchant is the seller and merchant of record, the Stripe fee is the merchant's, refunds and
disputes are debited from the merchant's Stripe balance, settlement and payouts are Stripe's, and what a merchant's balance cannot cover is Stripe's loss, not the team's (`losses.payments=stripe`; research
[`stripe-bd-cardholders.md`](../architecture/integrations/stripe-bd-cardholders.md) §8).

**A merchant who already has a Stripe account links it** (founders' C-15 option 2, D-1093; since 2026-12-07) instead of step 1:
ops sets payments `stripe.connect_client_id` (the platform's Connect OAuth client id, `ca_…`, in the global layer) and keeps
flag `payments.stripe.link_existing` on; in Stripe's Connect settings add the redirect URI `<return_base_url>/public/v1/payments/stripe/oauth`.
The merchant clicks **Link my Stripe account** (`POST /v1/payments/providers/stripe/link` → Stripe's OAuth page, `scope=read_write`,
a signed state valid 30 minutes), signs in to Stripe and approves. Owletly exchanges the one-time code once, stores only the
account id (never the deprecated tokens) and keeps it **only when it is the merchant's own Standard account** (D-587); the
merchant lands on `connect_return_url?stripe=link&result=…`:

| `result` | Meaning / do this |
|---|---|
| `linked` | done (audit `payments.provider.linked`, with any account it replaced); continue at step 2 |
| `not_merchant_owned` | an Express / Custom account (the platform would carry its losses): refused, nothing stored (audit `payments.provider.link_refused`); the merchant uses **connect** (step 1) instead |
| `declined` | the merchant cancelled on Stripe's page: try again |
| `failed` | the state expired (30 minutes) or the code exchange failed: try again; repeated failures → check `stripe.connect_client_id` and the redirect URI |
| `disabled` | flag `payments.stripe.link_existing` is off, or the client id is missing (503 `stripe_link_disabled` / `stripe_connect_client_missing` on the link call) |

In simulator mode the link is approved at once with a TEST Standard account.
Countries Stripe does not support for business accounts cannot onboard: they are served by another processor once their country pack offers one (ADR-0021); until then those tenants have no online
provider and cash on delivery or manual methods apply.

## 5. Test versus live

| Gate | What it is | Default |
|---|---|---|
| 1. Integrations mode | `OWLETLY_INTEGRATIONS_MODE=live` makes the hub build the live adapters at all (production only, ADR-0012, D-026) | `simulator` |
| 2. Credential mode | payments `credentials.bkash.mode`; billing `mode`. The platform Stripe key's mode follows the key prefix (`sk_test_` / `sk_live_` of `OWLETLY_STRIPE_SECRET_KEY`; no setting since CRED-2) | `test` |
| 3. Live flag | `payments.live_mode`, `billing.live_mode` (ops → Flags; global or per tenant) | **off** |
| 4. Adapter gate | the adapter refuses live keys unless the module passes `live_enabled=true`, which it does only when gates 2 and 3 hold | refused |

A `live` credential with the flag off shows reason `live_mode_gated`; the adapter answers 422 `payment_live_gated`. **Do not open gate 3 until** (a) the counsel items in ADR-0021 More Information are closed
for that rail, (b) the sandbox run of section 9 is recorded in the logbook, (c) the team's accounts (the bKash, Nagad and Stripe settlement accounts, all Lumetrix's — ADR-0028) are set up with the right
settlement bank accounts, and (d) the live webhook endpoints exist with live secrets. Go-live order: Stripe platform keys → Connect endpoint → one internal merchant → flag on for that tenant only
(per-tenant flag) → widen. Roll back by turning the flag off (new live payments are refused; existing attempts still finish) and, if needed, the provider's kill flag (section 8).

## 6. Webhook endpoints, secrets and rotation

| Endpoint | Provider | Authenticity | Secret / key | Notes |
|---|---|---|---|---|
| `POST /hooks/payments/stripe` | Stripe Connect events of the team's platform account | `Stripe-Signature` (HMAC-SHA256 over `t.body`, 5-minute tolerance) verified **before** parsing; the tenant comes from the event's connected `account` only, never from metadata | `OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET` (server `.env`, D-1676; `whsec_new,whsec_old` during a rotation) | 404 in simulator mode |
| `POST /hooks/billing/stripe` | Stripe Billing events of the platform account | same | billing `stripe.webhook_secret` (sealed global setting; `OWLETLY_STRIPE_WEBHOOK_SECRET` once billing overlays the hub — bug reported 2026-12-22) | 404 in simulator mode |
| `POST` or `GET /hooks/payments/bkash`, `/hooks/billing/bkash?t=<return token>`, `/hooks/billing/nagad?t=<return token>` (Nagad, 2026-12-02) | bKash / Nagad callbacks and notifications | **none** (bKash does not sign): the body is a hint, the payment is pulled and matched | — | routed by `paymentID` through a `SECURITY DEFINER` function |
| `POST /hooks/payments/sslcommerz` (IPN, a form POST; Bangladesh card contingency, 2026-12-03) and the shopper's browser return `POST /public/v1/payments/return/{token}` (SSLCommerz posts a form to it) | SSLCommerz, on the **merchant's own** store | `verify_sign` (MD5 keyed by the store password) is only a **filter**: missing, wrong, or another store's `store_id` → 401; a valid one is still a **hint**. Owletly routes by `tran_id`, then pulls the transaction query and the Order Validation API with the merchant's own credentials, and applies the payment only when `tran_id`, BDT and amount match exactly (D-588, D-589, D-601) | the merchant's own `store_passwd` (tenant setting, masked); Owletly has no secret of its own for this endpoint | the merchant sets the IPN listener in its SSLCommerz panel (section 3.2 step 5); the browser return body is never read |
| `POST /hooks/payments/simulator`, `/hooks/billing/simulator` | the simulator | `X-Owletly-Signature` HMAC | key derived from `OWLETLY_LINK_SECRET` | 404 outside simulator mode |

Every delivery is persisted under the provider's event id (`payments.webhook_events`, `billing.webhook_events`: a digest, never the body) and acknowledged 200 once persisted; duplicates are
acknowledged and dropped; a provider outage while pulling leaves the event `failed` with a retry job and still answers 200. A redelivery of an event whose processing failed is processed again.
Forged, tampered, expired and unsigned Stripe bodies answer 401 and change nothing.

**Rotate a Stripe webhook secret** (Stripe's "roll secret" keeps the old one valid for a window): (1) in Stripe roll the endpoint secret with an expiry, (2) set the variable
(`OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET` or `OWLETLY_STRIPE_WEBHOOK_SECRET`, D-1676) to **`whsec_new,whsec_old`** (comma separated; every value is tried), `gen-secrets.sh --check`, restart both core containers,
(3) watch `payments_webhooks_total{result="rejected"}` (or `billing_webhooks_total{outcome="rejected"}`) stay at zero for a day, (4) remove `whsec_old` and restart again.
**Rotate the Stripe API key**: create a restricted or new secret key, write it to `OWLETLY_STRIPE_SECRET_KEY`, `--check`, restart, run a test payment, expire the old key in Stripe; no state depends on the key.
**Rotate bKash credentials**: a merchant writes its new values in its console (per workspace, vault); Owletly's own billing account changes in `OWLETLY_BKASH_*` with a restart.
**`OWLETLY_LINK_SECRET`** signs every public link (checkout links, shield's advance pay and return links, payment return links, billing pay and return links, notify's unsubscribe links, play / try links, simulator sessions). **Rotate it with an overlap** (2026-12-12, BUG-0479; every link since 2026-12-18, BUG-1001):
(1) generate a new secret (≥ 32 characters, `openssl rand -base64 48`); (2) set `OWLETLY_LINK_SECRET_PREVIOUS=<old secret>` (comma separated if a rotation is still running) and `OWLETLY_LINK_SECRET=<new
secret>` in core.env; (3) restart core (it refuses a previous secret equal to the current one, shorter than 32 characters, or in prod a dev or other Owletly secret); (4) keep the old one for **at least
7 days** (billing return links; payment return links and the 30-minute Stripe link state need far less) or **120 days** to keep every e-mailed invoice pay link working (the console and every new
reminder carry a fresh link, so dropping it earlier only breaks old e-mails), and as long as the shopper links it signed live: checkout links (`link_ttl_hours`; a used link and its
order-status link answer for `order_status_ttl_hours`), advance links (the advance's expiry; the return link a week past it), play / try links (their TTL) and notify's unsubscribe links (180 days;
the next e-mail carries a fresh one); (5) remove `OWLETLY_LINK_SECRET_PREVIOUS` and restart. While the old secret is listed, every link signed with it keeps working: payments and billing (BUG-0479),
and since 2026-12-18 (BUG-1001) checkout links, shield's advance pay and return links (a shopper who comes back through payments' return link lands on a live advance page), notify's
unsubscribe links and play / try links. A checkout, play or try link the console shows again after the rotation is re-derived with the new secret; it is accepted as the same link (same id,
tenant and expiry), so it keeps working after the old secret is dropped. Only the simulators' own session tokens and webhook key and closer's simulated Meta app secret (simulator mode only)
still **die at the rotation** (a simulator payment page open at that moment fails; the reconcile job still pulls every attempt, so no money is lost), so rotate off-peak. A secret that **leaked**
is rotated without the overlap: it must not verify anything any more.
Secrets never appear in logs, audit rows or any `/ops/v1` response (presence only, masked).

## 7. Day-to-day operations

**A shopper paid but the order is still waiting.** (1) Console → Payments → Transactions → the attempt: status and its **webhook trail**. (2) **Sync**: `POST /v1/payments/attempts/{id}/sync` (pulls the provider now).
(3) Ops: action `payments.reconcile_provider {provider, since}` for the tenant (pulls every open or recently paid attempt since `since`, default 7 days, and retries pending refunds with their original idempotency keys).
(4) A Stripe event that never arrived: check the Connect endpoint's secret and `payments_webhooks_total{result="rejected"}`; replay with `payments.replay_webhook {event_id}` (re-pulls the object; raw bodies are not stored).
Jobs also do this on their own: `payments.expire_attempts` every minute, `payments.reconcile_pending` every five minutes (open attempts not synced for two minutes), `payments.sync_settlements` every six hours,
`payments.refresh_connect` hourly, `payments.process_webhook` for events whose pull failed (ten tries).

**An attempt shows `late_capture`.** Money moved after Owletly had closed the attempt (cancel or expiry race). The money is recorded, not dropped. Decide with the merchant: keep it against the order or refund it.
**bKash shows paid but Owletly expired it:** by design an approved but unexecuted bKash payment is not taken; ask the shopper to retry, or reconcile with the merchant's bKash statement.

**Refunds** (permission `payments.refund`, owner and admin): console → the transaction → **Refund**, or `POST /v1/payments/attempts/{id}/refund {"amount": {"minor": 50000, "currency": "BDT"}, "reason": "…"}`
(omit `amount` for everything still refundable). 201 = succeeded, 202 = pending at the provider; 409 `refund_in_progress` (one pending refund per attempt), 422 `refund_exceeds_captured`,
`payment_not_refundable`; 503 `refunds_disabled` when the flag `payments.refunds` is off. Refund amounts are bounded by captured minus refunded minus lost disputes. A **return** of an order paid online is refunded by
sales automatically (job `sales.refund_online_payment`). Books: an open credit note is paid first, otherwise the customer advance is reversed. A refund made in the provider's own dashboard is picked up by the webhook or the
reconcile job and appears as a refund with origin `provider`. Refunding returns money the merchant's account holds; Owletly moves nothing.

**Disputes (chargebacks), Stripe only.** `charge.dispute.created` → attempt `disputed`, row in Payments → Disputes, event `payments.dispute.opened`, books moves the amount to **1157 Payments held in disputes**.
Evidence is submitted **in the merchant's own full Stripe Dashboard** (every connected account has one since 2026-12-03: `stripe_dashboard.type=full`; Owletly does not host evidence submission). `charge.dispute.closed`: won →
money back to clearing; lost → recorded as `dispute_lost` (never a refund) and books pays the capture back from the hold; sales records the loss on the order. Liability: the dispute amount and fee are debited from the
merchant's Stripe balance; with Standard-equivalent accounts what the balance cannot cover is Stripe's (`losses.payments=stripe`), not the team's — Owletly and Lumetrix carry no buyer-payment risk (D-587). ADR-0021 counsel
item 6 should be confirmed against this (and with Stripe for Lumetrix's platform).

**Settlements and fees.** `payments.settlement.recorded` is published when a Stripe payout is **paid** (pending and in-transit payouts are recorded and published once paid; failed or cancelled ones never):
books posts Dr bank (net) + Dr gateway fees `6310` / Cr clearing `1156`. bKash has **no payout API**: its fees stay with the merchant's bank and wallet reconciliation (books → bank statement import).
`payments.sync_settlements {since}` pulls payouts on demand. Clearing accounts should net to zero after a payout; a non-zero balance is the first thing to inspect when the ledger and the provider disagree.

**A merchant cannot take payments.** `GET /v1/payments/providers` and ops → tenant → Payment providers show the first failing `reason` (section 11).

### 7.1 Advance fees (shield on payments, since 2026-12-02)

shield's advance delivery fee on risky cash-on-delivery orders is collected **through this module** (ADR-0021 step 4; [`shield.md`](../architecture/modules/shield.md) §3.1): a payments attempt with
purpose `advance_fee`, ref `sales.order <order>`, on the provider the shopper chooses among the merchant's usable ones (Bangladesh: the merchant's own bKash merchant account, plus its SSLCommerz
store for cards under the contingency of section 3.2; never Nagad — not a shopper rail, D-1120, section 3.1). The legal frame is the Digital Commerce Operation
Guidelines 2021 as researched in [`kb/legal/bangladesh-payments-and-bkash.md`](../legal/bangladesh-payments-and-bkash.md) §5 — **research, not reviewed by counsel**; every number below is an
operator-editable setting with its source (`GET /v1/shield/compliance` shows the rules, sources and warnings for a workspace).

* **Prerequisite.** bKash must be enabled and ready for the merchant (section 3; under the card contingency SSLCommerz counts too, section 3.2). Without a usable provider shield sends the order to **manual review** with "cannot be collected online: set up bKash under
  Payments → Providers" instead of sending a dead link. Fix the provider, then the merchant re-requests the advance (override `advance_fee`) or approves.
* **Flow.** shield sends the link; the shopper opens it and picks the provider; `POST /public/v1/shield/advance/{token}/pay` opens a payments attempt and redirects to bKash (SSLCommerz's page for a card under the contingency; the TEST page in simulator mode). A declined
  or expired attempt (`attempt_ttl_minutes`, 30) only closes that attempt — the shopper can try again until the advance's own deadline (`advance_fee_ttl_hours`, 24); at the deadline the open attempt is
  cancelled and the order goes to manual review (D-046; `advance_fee_expired_action = cancel` is the merchant's opt-in). Captured → order `ready_for_dispatch`.
* **Accounting: exactly once.** books and sales record the advance from `payments.payment.captured` / `.refunded` only; `shield.advance_fee.paid` / `.refunded` with `rail: "payments"` are ignored by
  both. A books advance line therefore reads source `payments:attempt:<id>:captured:advance`. Two postings for one advance = a bug (check `rail` on the shield event).
* **Refunds.**
  * *Order cancelled after the advance was paid*: shield refunds the **full** amount still held **to the original payment** automatically (`advance_refund_on_cancel`, default on) and starts the
    refund clock: `refund_due_at` = cancellation + `advance_refund_due_days` (default **3**; **1–10** for a Bangladeshi workspace, DCOG ৩.৫.১), or + `advance_refund_force_majeure_hours` (**72**,
    ৩.৪.৪) when the cancellation reason names force majeure or out of stock. Event `shield.advance_fee.refund_due`.
  * *Late, duplicate or mismatching payment* (unallocated advance): same clock; the merchant reinstates the order (override `auto_approve`, which applies the late payment and clears the clock) or
    refunds it (`POST /v1/shield/advance-payments/{id}/refund`).
  * *Refund overdue*: `shield.advance_fee.refund_overdue` at `refund_due_at` while money is still held. Refund by hand now; when Owletly cannot refund (below), refund off-platform and record it.
  * *Who is told*: the workspace's owners get an email (and an SMS where they opted in) for every refund to make by hand — a late or duplicate payment, automatic refunds off, or an automatic
    refund refused for good (`refund_due` again with `automatic: false` and the `failure_code`) — and an urgent one when it is overdue (templates `shield_advance_refund_due` /
    `shield_advance_refund_overdue`, once per advance and deadline; BUG-0503). An owner who says they heard nothing: check notify's delivery log (`GET /v1/notify/messages`) and their alert preferences.
  * *A refund Payments shows as pending*: payments publishes only a refund's success, so shield follows a pending refund itself (job `shield.advance_refund_check`: at once for a manual refund,
    else after 15 min, then at doubling intervals up to 6 h, for 7 days). When payments' retry fails for good, the owners are told at once with the refund's `failure_code` (`refund_due` again,
    with `payment_refund_id`); when the refund was handed to the merchant (`failure_code: refund_manual_required`), they are told to confirm it under Payments → Refunds. For Nagad
    (`refund_mode: manual`, no refund API) they first refund it in the Nagad merchant panel. For a provider with a refund API (`refund_mode: api`: a bKash refund whose answer was lost, or
    one SSLCommerz accepted without its reference; since 2026-12-19, BUG-1002) the email, SMS, the Shield card and the refund's toast say the provider may already have made it: **look in the
    provider's merchant panel first**, confirm it with the provider's reference if it is there, and only otherwise refund it there and confirm it. Each payments refund is announced once; a manual refund the merchant cancelled is not (the overdue alert
    still follows). A refund still pending after 7 days is no longer followed (log `advance refund still pending at payments`): look it up under Payments and reconcile the provider.
  * `refund_window_closed`: bKash refunds a payment only within **60 days** (`advance_refund_window_days`; bKash's own refusal, error 2071, gives the same code, also on a refund made under
    Payments and as the refund's `failure_code`). Refund from the merchant's bKash account by other means (e.g. send money to the payer's wallet from the merchant account, per the merchant's bKash
    agreement), record it on the advance (below) and in books (`POST /v1/books/payments`, outbound, reason "advance refund").
  * **Recording a refund made outside Owletly** (since 2026-12-18, BUG-1021): the advance card's **Record refund made outside Owletly** (`POST /v1/shield/advance-payments/{id}/record-refund`
    `{amount_minor?, reference, reason}`, role with `shield.override`) is offered when Owletly cannot refund the money still held (`refund_outside` on the advance: `no_online_payment`,
    `refund_window_closed`, `wallet_rest`, and since 2026-12-19 `no_refund_api`: a Nagad advance on the deprecated wallet rail; `refund_window_closed` also covers a wallet-rail bKash advance
    past 60 days, whose refund shield now refuses before asking bKash). Enter the provider's refund transaction id. No money moves; the advance's refunded amount grows, and once nothing is held the refund deadline and its
    overdue alert stop (audit `shield.advance_fee.refund_recorded`). Books does not see it: record the refund there too. Any other advance answers 409 `refund_through_owletly`: use **Refund to the
    customer**. Before this, such an advance stayed "Refund due/overdue" for ever.
  * `insufficient_provider_balance`: the merchant's bKash **collection balance is too low** (bKash pays refunds from it, error 2023; since 2026-12-12, BUG-0505 — before, this was a bare
    `refund_failed`). Never retried by itself: the merchant tops up the bKash merchant account, then refunds again.
  * `refund_failed` / `payment_rejected` (`wallet_rejected` on shield's own wallet path): bKash refused for another reason (the rejection carries bKash's message and code); read it, fix it, refund again.
  * A bKash refund whose **answer was lost** (a timeout, a dropped connection or a gateway error after Owletly sent it, or an answer that arrived cut off or empty; since 2026-12-18, BUG-1002, and 2026-12-27 for the cut-off and empty answers) may already be made: bKash takes no idempotency key, so Owletly never sends it again. Under Payments it becomes a pending **manual** refund (audit `payments.refund.manual_required`, reason `provider_outcome_unknown`; the payment page says to look before refunding). **Look in the bKash merchant panel first**: if the refund is there, confirm it with bKash's refund transaction id (`POST /v1/payments/refunds/{id}/confirm`); if not, withdraw it and refund again. The same happens to a bKash refund that bKash answered but Owletly could not record (a failed write, the core killed mid-refund): it stays pending, untouched for 5 minutes in case its call is still under way (the ops action `payments.reconcile` never sends a refund whose call is under way), then becomes such a manual refund; the core log line "the provider answered a refund but its answer could not be recorded" carries bKash's refund transaction id. On shield's deprecated wallet path the same case answers 503 `refund_outcome_unknown` once and is never sent again (since 2026-12-22, BUG-1092 / BUG-1108): the advance shows `refund_outside: refund_outcome_unknown`, the automatic refund job stops, the owners get the same look-first alert, and a further "Refund to the customer" answers 422 `refund_outside_owletly`; look in the bKash panel, then **Record a refund made outside Owletly** (`POST /v1/shield/advance-payments/{id}/record-refund`) with bKash's reference, whether you found the refund there or made it.
  * `refund_outside_owletly`: Nagad has no refund API; refund from the Nagad merchant panel and record it. Also answered for a paid advance with no payments
    attempt (the demo seed's historical advances: no provider knows those payments; BUG-0523): refund from the wallet's merchant panel, then record it on the advance (above) and in books.
    On the deprecated wallet rail (since 2026-12-19) also for a Nagad advance and for the rest of a partly refunded advance (before: 409 `not_refundable`).
  * A **refused** delivery's advance is never refunded automatically: whether the merchant may keep it is open with counsel (Q8d); books keeps it as a liability (`advance_on_refusal = refund`) until
    the merchant decides.
* **Disclosures.** For a Bangladeshi workspace the advance page shows a Bangla-first block before the pay buttons (seller and identity number, what the advance covers, delivery time, refund policy and
  deadline, refusal policy (needs counsel), consent, complaint channel). Merchants fill `merchant_name`, `merchant_identity_type` / `merchant_identity_number` and `complaint_contact` in shield settings;
  `GET /v1/shield/compliance` warns while they are empty.
* **In-flight wallet advances (deprecated).** Advances requested before 2026-12-02 finish on shield's old wallet path (callbacks `/hooks/shield/{bkash,nagad}/…`, wallet refunds). ops → Modules →
  shield health → `legacy_wallet_advances` counts them. Run the global action **`shield.migrate_advance_payments`** with `dry_run: true` (the default) to list them per workspace, then
  `dry_run: false` to move the open ones onto payments on the same link (each is verified with the wallet one last time first; a wallet payment completed later is kept and owed back). Paid ones
  remain refundable through the wallet. The migration is idempotent; rerun until `remaining.open` is 0.
  **Removing the old wallet code** (founders' P3-13, D-1098: only after bKash's 60-day refund window): shield health →
  `legacy_wallet_removal` says `removable: true` once nothing is open on the wallet rail and the newest paid wallet
  advance is older than 60 days (`removable_after` gives the date). Only then may engineering delete the deprecated
  path, as a reviewed change.
* **Nagad advances (history: 2026-12-02 to 2026-12-07 only).** Nagad was offered on the advance page beside bKash for those six days; since D-1120 (section 3.1) the page offers bKash (and cards
  under section 3.2), never Nagad. Advances paid by Nagad in that period still finish on their own: a refund of one (cancellation) becomes a **pending manual refund** — refund the payer in the
  Nagad merchant panel, then confirm it in Owletly (section 3.1).

## 8. Kill flags and kill switches

| Tool | Stops | Keeps working | Use for |
|---|---|---|---|
| **Provider kill flag** `payments.provider.bkash.enabled` / `payments.provider.nagad.enabled` / `payments.provider.stripe.enabled` / `payments.provider.sslcommerz.enabled` (ops → payments → Flags, global or per tenant; set `false`; all default on) | **new** payments: `CreatePayment` answers **503 `provider_disabled`** (reason `provider_killed`); checkout falls back to the other choices | verified webhooks, pulls and refunds: payments already started finish (the client builder does not check enablement, and the Stripe and bKash hooks are not stopped by it) | a provider outage or incident; one merchant's broken credentials; a suspected fraud pattern |
| `billing.provider.bkash.enabled` / `billing.provider.nagad.enabled` (default on; global or per tenant) | **new** payments of Owletly's own invoices by that wallet (503 `provider_disabled`; the other wallet is still offered) | payments already opened, callbacks, pulls | a wallet outage or incident on the team's account |
| `payments.bd_card_contingency` (default **off**; global or per tenant) | while off: SSLCommerz for Bangladeshi workspaces (listed unavailable, reason `contingency_off`; enable, credentials and new card payments refused 422) | card payments already started, their IPNs, pulls and refunds | the Bangladesh card contingency (section 3.2): on only when bKash or Nagad rejects Owletly |
| `billing.bd_card_contingency` (default **off**; global or per tenant) | while off: the card option for Bangladeshi workspaces' **Owletly subscription** (never shown; a card request takes the usual path) | running card subscriptions, their renewals, failures and cancellations | the subscription side of the Bangladesh card contingency (section 10.5); **in live mode refused** (422 `counsel_not_cleared`) until billing's `bd_card_contingency_counsel_cleared` is true |
| **Operator provider override** (ops → tenant → Payment providers → Operator override; payments actions `payments.set_provider_override` / `payments.clear_provider_override`, a reason each; section 3.4) | for **one workspace**, the pack providers it withholds: listed unavailable with reason `operator_override`, new payments 422 `provider_unavailable`, the merchant cannot enable them; never adds a provider the country does not offer | payments already started on a withheld provider, their webhooks, pulls and refunds; the merchant's own enablement (restored on clear) | a deliberate per-merchant decision the merchant is told about (with the reason): bKash reviewing that merchant, keeping it out of the card pilot, cards only for it |
| `payments.refunds` flag off | refunds (503 `refunds_disabled`; shield's automatic advance refunds retry; after the last attempt the owners are told to refund by hand, and the overdue alert fires at the deadline) | captures, webhooks | a refund bug |
| `payments.live_mode`, `billing.live_mode` off | live credentials (section 5) | test and simulator | roll back a go-live |
| `billing.suspend_on_nonpayment` off | suspensions: dunning stops at `grace` | reminders, invoices, payments | a billing mistake that would suspend good tenants |
| **Module kill switch** `payments` or `billing` ([`kill-switch.md`](kill-switch.md)) | routes (503 `module_killed`), jobs and consumers of that module; port mutations; the **hooks answer 503** so providers retry after release | reads of other modules | corrupted postings or a runaway loop. Unlike the generic webhook rule in the kill-switch runbook, these two modules answer 503 on their hooks (providers retry for days); nothing is lost because Stripe retries and bKash callbacks are re-pulled by the reconcile job after release |

Procedure for a provider kill: flip the flag (global or the tenant), verify with a `GET /v1/payments/providers` (`killed: true`) and a failing `CreatePayment` (503), open an incident ([`incident-response.md`](incident-response.md))
if shoppers are affected, release by setting the flag back (clear the override or `true`). An **auto-drafted incident on a provider error rate is not built**: watch `payments_provider_errors_total{provider,op}`.

## 9. Sandbox run (the live gate)

ADR-0021 requires a recorded sandbox run per adapter before any live traffic. Run these on the **staging set** ([deploy §7.3](deploy.md#73-the-staging-set-deployprodstagingsh)) with real test credentials (never in
the dev stack's simulator mode) and write the result in [`kb/logbook/sandbox-runs.md`](../logbook/sandbox-runs.md) (one section per run, heading `## YYYY-MM-DD <provider> — <what>`: stack version, credential
mode, each step's outcome, request ids, bugs filed). Do not paste secrets. **Then open the rail** (2026-12-22, beta plan A5): the ops action `payments.open_live_rail {provider, sandbox_run}` takes the run's
heading (the provider in the heading must be the rail's, the date today or earlier — the heading carries the operator's local date, so one day past the UTC date is accepted and a later one refused;
Nagad is refused, D-1120) and `owletly alpha status` turns the rail's gate `payments.live_rail.<provider>` green;
`payments.live_mode` switched on — globally or for one workspace — while a rail has no recorded run blocks graduation. `payments.close_live_rail {provider, reason}` withdraws the record (switch the flag off too to
stop live money now). Neither action moves money: the flag and the credentials' `mode` still do.

| # | bKash sandbox (merchant-owned credentials) | Stripe test mode (platform + connected test account) |
|---|---|---|
| 1 | Create payment → redirect → approve with a sandbox wallet → return → **execute** → attempt `captured`, amount and currency match, fee shown | Connect onboarding of a test account to `charges_enabled`; `account.updated` received; the created account reports `type=standard` and the Standard controller values, and the checkout request carries no `application_fee_amount` |
| 2 | Decline and cancel paths: attempt `failed` / `cancelled`, stock hold released at checkout | Checkout with test card `4242…` → webhook verified → pull → `captured`; 3-D Secure test card → `requires_action` then captured |
| 3 | Forged callback (wrong `paymentID`, wrong amount): nothing changes | Forged and replayed webhooks: 401 / duplicate, no state change; secret rotation with two secrets |
| 4 | Refund full and partial; refund over the captured amount refused | Refund full and partial; refund in the Stripe dashboard appears as origin `provider` |
| 5 | Idempotent retry of the create call after a timeout does not double-charge | Dispute simulation (Stripe test dispute card): `disputed`, books holds, close won and lost |
| 6 | — (no payout API: confirm fees against the wallet statement) | Payout recorded with fees; books clearing nets to zero |
| 7 | Flow A: invoice pay link end to end on the team's test account | Flow A: subscription checkout, trial, renewal, failed renewal → dunning, cancel; a renewal with Stripe's "authentication required" 3-D Secure test card (`4000 0027…`) → `invoice.payment_action_required` → the owner's link → confirmed → paid |

Each failure becomes a bug in `kb/logbook/bugs.md`. Only after a clean run and the counsel items may gate 3 of section 5 be opened.

**SSLCommerz sandbox (the Bangladesh card contingency; added 2026-12-03 by the KB editor, to be confirmed by the first run).** The adapter was built from SSLCommerz's documentation and exercised only against an `httptest` fake. Before `payments.bd_card_contingency` is switched on for real money, run this in staging with a **sandbox store** that a test merchant created itself
(`developer.sslcommerz.com/registration/`; the sequence is the research's [§12](../architecture/integrations/sslcommerz.md)), with `payments.bd_card_contingency` on for the test workspace only, and record each step in the logbook:

| # | Step | Expect |
|---|---|---|
| 1 | Save the sandbox `store_id` / `store_passwd` (mode `test`), enable `sslcommerz`, open a pay-first checkout of 10.00 BDT or more, choose **Pay now by card** | a session with `GatewayPageURL` on `sandbox.sslcommerz.com` (https, on the configured host); the attempt is `requires_action` |
| 2 | Pay with a sandbox test card, with and without OTP | an IPN arrives (401 if `verify_sign` is wrong), the attempt is `captured` **only after** the Order Validation API; amount, `tran_id`, `bank_tran_id` and `store_amount` recorded; books shows 1155 and the fee in 6310; the shopper's browser return changes nothing by itself |
| 3 | Decline, cancel and abandon paths; a payment made by a wallet channel (`channels: all`) | `failed` / `cancelled` / `expired` and the stock hold released; wallet payments validated the same way |
| 4 | Forged IPN (wrong `val_id`, wrong amount, another store's `store_id`, no `verify_sign`) | no state change (`payments_amount_mismatch_total` for a mismatch); research Q-S6 on whether a repeated `tran_id` is rejected |
| 5 | Lose the IPN and the return (block them) | the reconcile job (5 minutes) finds the payment by its session query and captures it |
| 6 | Full and partial refunds; a refund whose answer is lost | pending until the status query says `refunded`, then `payments.payment.refunded`; the live refund API needs Owletly's egress IP registered (research Q-S7) |
| 7 | A shopper without an e-mail address, a shopper with a long name or phone | accepted, or the exact SSLCommerz refusal recorded (research Q-S4) |

Also confirm with SSLCommerz in writing, before any live merchant: that a merchant may authorise Owletly to operate its store (Q-S1), that Owletly-hosted pages satisfy its website review (Q-S2), the settlement and proof-of-delivery process (Q-S3) and the wallet channel key (Q-S5).
**Stripe test mode for the subscription contingency:** the Flow A row above, run with a Bangladeshi test workspace and `billing.bd_card_contingency` on (section 10.5): hold without export evidence, checkout, adoption by the verified subscription, renewal, a 3-D Secure renewal, failed renewal, cancel and return to the Bangladesh rail.


## 10. Billing: dunning, suspension, reactivation, manual reconciliation (Flow A)

**Lifecycle in brief** ([`billing.md`](../architecture/modules/billing.md) §3, flow in [`overview.md`](../architecture/overview.md) §6.6): a new workspace starts a trial (`trial_plan` growth, 14 days) →
the owner buys a plan (BD: a BDT invoice with a bKash pay link; elsewhere: Stripe Checkout) → renewals (BD: a new invoice each cycle; Stripe charges the card). An unpaid invoice is **due** on day 0, the
subscription becomes **past due** on day 1, reminders go to the owners on days 0, 3 and 7 (`dunning_schedule_days`), the last reminder starts **grace** (`grace_days`, default 7) and at day 14
the workspace is **suspended** (`platform.tenants.status = suspended`, the existing `tenant_suspended` path) unless `billing.suspend_on_nonpayment` is off. **A payment ends dunning at any stage**,
lifts a billing suspension at once and restarts a period that already ran out. A suspension an operator made for another reason is never lifted by billing. The sweep runs hourly; a late sweep takes every overdue step.

A suspended workspace cannot sign in and every `/v1` route answers 403 `tenant_suspended`, **but the public pay link in the notices still works** (it is how a suspended merchant pays; a pay link stays valid
for 120 days after the invoice's due date). Tell the merchant to use the link in the last reminder, or simply to sign in: since 2026-12-12 the **owner's** refused sign-in shows why the
workspace is suspended and a button to the same link (card rail: confirm the 3-D Secure payment or update the card); other members are told nothing more (BUG-0438). An **owner who
also has an active workspace** is signed in to that one instead: the console then shows "Your workspace … is suspended" above every page and lists it under **Suspended** in the
workspace switcher; **How to reactivate it** (or choosing it in the switcher) opens the same link. If they dismissed that notice, it comes back in a new browser session; the switcher
entry stays. An owner who was **already signed in** when the workspace was suspended sees "This workspace is suspended" above every page with **Sign in again to pay** (or **Pay now** when
the console still knows the link): it signs them out and the new sign-in shows the link; the workspace switcher offers **Sign in again** too. An operator suspension shows no link ("contact Owletly support"). The reminders themselves are console notices only (no e-mail yet), so a merchant who has not signed in
since the invoice was issued learns of it at the next sign-in. There is no console for a suspended workspace yet (billing.md §12).

| Situation | Do this |
|---|---|
| See a tenant's state | ops → Tenants → the tenant → **Billing** panel (`GET /ops/v1/tenants/{tid}/billing`): plan, status, rail, collection, issuer, past-due date, entitlements, good standing, and its **latest 25 invoices from billing** with their ids (what `mark_invoice_paid` and `void_invoice` take; since 2026-12-12, BUG-0453 — before, only the invoice events of about the last 7 days). Overview shows counts per status and **MRR per currency** |
| A merchant paid (bKash or Nagad) but billing did not notice | have the merchant open the invoice's pay link again with the same wallet (`?provider=bkash` or `nagad`: the open attempt is pulled, a bKash one executed); if the money arrived outside the rail, use **manual reconciliation** below |
| A merchant paid twice (started on Nagad, paid by bKash, then finished the Nagad page), or paid an invoice that was voided meanwhile | the extra capture is recorded, never dropped (`payment_unapplied` notice, audit `billing.payment.unapplied`) and **owed back** to the wallet or card it came from: section 10.6 |
| A merchant paid by card but billing did not notice (lost webhook) | action `billing.sync_from_stripe` for the tenant (pulls and mirrors the Stripe subscription; the latest card checkout not adopted yet — a first card plan, a new plan after a cancelled one, or a plan change, whose replaced subscription is then cancelled — is pulled by its session and adopted: outcome `active`; while it is unpaid the stored subscription is mirrored, or `pending` when there is none; BUG-0572) |
| Manual invoice reconciliation (bank transfer, cash, bKash or Nagad outside the pay link) | action **`billing.mark_invoice_paid {invoice_id, reference, account?}`** (dangerous: `confirm: true` and a reason). It applies the payment exactly like a provider payment (`payment_ref = manual:<reference>`), ends dunning and lifts a billing suspension. Keep the bank, bKash or Nagad transaction id in `reference`, and set `account` (`bkash` or `nagad`) to the settlement account the money reached so revenue counts it there; it is audited |
| Forgive an invoice | **`billing.void_invoice {invoice_id, reason}`** (dangerous). Voiding the unpaid renewal ends dunning and lifts a billing suspension. A voided invoice keeps its number (numbers are gapless per rail and year) |
| Give a merchant time | **`billing.reactivate_tenant {days?, reason?}`**: lifts a billing suspension without payment, status `grace` until now + `days` (default `grace_days`); after that dunning suspends again. Or **`billing.extend_trial {days}`** for an Owletly trial |
| Comp or migrate a plan | **`billing.set_plan {plan_code, reason?}`**: starts the plan now without payment (409 while an invoice is unpaid or for a Stripe-managed subscription: change it in Stripe, then sync) |
| Rehearse dunning | **`billing.run_dunning {as_of?, tenant_id?}`** (global): runs the sweep now and returns a report; `tenant_id` limits it to one workspace — always pass it with `as_of` on a shared stack, or every workspace is renewed, dunned and suspended as of that time; `as_of` (a future time) is refused in production |
| Stop suspensions platform-wide | flag `billing.suspend_on_nonpayment` off (dunning stops at grace); turn back on after the fix |
| Plans are advisory or enforced | flag `billing.enforce_entitlements` (default off): on, every plan change makes the plan's modules the workspace's enabled modules (identity, ops and billing are never disabled) |
| Change prices, trial length, dunning days, grace, issuer text | billing settings (global layer) `plans`, `trial_days_default`, `dunning_schedule_days`, `grace_days`, `issuer_bd`, `issuer_intl`. A broken catalog answers 503 `billing_settings_invalid` and degrades health instead of charging a wrong price. International prices are placeholders until set |

Invoice numbers are `OWL-BD-<year>-<6 digits>` and `OWL-INT-<year>-<6 digits>`, gapless per rail; the BD sequence restarts each **fiscal year** (July–June, Mushak-6.3; the year in the
number is the fiscal year's start), the international one each calendar year (`issuer_*.fiscal_year_start_month`). Credit notes have their own sequences (`OWL-BD-CN-…`, `OWL-INT-CN-…`).

### 10.1 Tax on Owletly's own invoices (billing 0.2, country-locked)

Procedures for changing a rate, adding a country, filing-support exports and the go-live checklist are in [`tax.md`](tax.md); this section is the billing-side summary.

**Not tax advice.** Rates and rules come from the research in [`kb/legal/tax-per-market.md`](../legal/tax-per-market.md) and are **unverified by an adviser** until
`tax.rules.<country>.verified_by_adviser` is set with the adviser's name recorded in the research's *Counsel status*. Every invoice snapshot and the health details
(`tax_setup_warnings`) say so.

* **Who taxes what.** The regime is the **rail's** (ADR-0028: Lumetrix issues every rail; the rail profile names the regime): `issuer_bd` (always BD) → **BD VAT** on the Bangladesh rail
  (bKash, Nagad); `issuer_intl` (AU) → **AU GST** on the Stripe rail. The workspace's country chooses the rule: domestic (BD → BD: `VAT15`; AU → AU: `GST10`) or foreign (AU → elsewhere:
  `GST_EXPORT` 0 % only with a declared **business** customer and **no Australian establishment**, otherwise `GST10` until an operator reviews). A BD workspace is never billed on the
  international rail and vice versa: such an invoice is refused with 422 `billing_country_locked` (only possible after a country migration).
* **Rates are not billing's.** The rate of each code (and its effective date, rounding, invoice rules) comes from the platform tax engine (`internal/platform/taxpack`, operator overrides in
  books' global setting `tax_rate_overrides`). Billing chooses only *which code* applies: settings `tax.rules.BD.domestic_code` (`VAT15` | `VAT5` | `VATEX`, C-BD-6) and
  `tax.rules.AU.{domestic_code, foreign_code, foreign_fallback_code}`. The schema offers only that country's codes: putting `GST10` under BD is refused at write time.
* **Prices declared net or gross** per currency: `tax.price_basis` (defaults `BDT: inclusive` — the Tk price is the total and VAT is carved out; `AUD: inclusive`; `USD: exclusive`).
  Changing it affects invoices issued afterwards only.
* **The issuer**: billing's global setting `issuer` is Lumetrix's legal data — `legal_name`, `abn`, `address_lines`, `email` (ADR-0028; entered by an operator in ops, never in code). Once the
  ABN is set it is printed as an additional seller field (`abn`) on **both** rails; the registration under the regime's label stays each rail profile's `registration_id`
  (`issuer_bd.registration_id`, the BIN a Mushak-6.3 requires — the ABN never replaces it; `issuer_intl.registration_id`, where the ABN is the registration). Until the rail's registration is set its invoices print a warning. If the issuer is **not registered** for VAT / GST on a rail, turn that profile's `tax_registered` off:
  its invoices then carry no tax and are plain "Invoice" documents (an unregistered business must not charge GST or issue Mushak-6.3). If a wallet ever requires a Bangladesh-registered
  **collection agent**, record it in `bd_collection_agent` (`legal_name`, `bin`, `address`): Bangladesh invoices then carry one extra legal line (`tax.collection_agent`); it is never a holder.
* **What an invoice carries**: `net_minor + tax_minor = amount_minor`, per-line code / rate / tax, and a frozen `tax` snapshot (regime and version, code, rate, inclusive, title "Tax Invoice"
  + Mushak-6.3 for BD / "Tax invoice" for AU, issuer and buyer with their BIN / ABN, the regime's required fields, source URL, `verified_by_adviser`, warnings). A rate change never
  rewrites an issued invoice. **Invoices issued before 0.2 are `tax_status: legacy`** (tax 0) and are not changed.
* **Buyer details** (workspace → Billing → Tax details, `PUT /v1/billing/tax-profile`): legal name, address, BIN / ABN / tax id, business or consumer, VAT withholding entity (BD),
  Australian establishment (outside AU). A plan purchase is refused with 422 `tax_profile_required` (and the missing fields) when the tax invoice must show the buyer (BD above Tk 25,000;
  AU at A$1,000 or more; an export to a business needs its tax id). A **consumer outside Australia** is refused with 422 `tax_review_required`; after checking (with the adviser if in doubt)
  run **`billing.review_tax_profile {note}`** for the tenant (audited; `clear: true` removes it).
* **Stripe rail**: billing creates one Stripe **tax rate** per (regime, code, rate, inclusive) on the team's account (`POST /v1/tax_rates`, metadata `owletly_tax_key`), stores the id in
  `billing.provider_tax_rates` and attaches it to the subscription Checkout Session line; Stripe then charges it on every renewal and billing **mirrors the tax from the verified
  `invoice.paid` / `invoice.payment_failed` events** (`tax_status: provider`; a difference from the expected tax is a warning on the invoice). **Existing Stripe subscriptions keep the
  tax rate they were created with**: after a rate change or a price-basis change, have the merchant re-subscribe (plan change) or update the subscription's tax rate in the Stripe dashboard.
* **VAT withheld at source (BD VDS)**: a workspace that declares itself a withholding entity (any limited company, turnover ≥ Tk 10 crore) is invoiced in full but pays
  **`amount_due_minor` = total − VAT** by bKash; the VAT part is `vds_status: pending` until the Mushak-6.6 certificate is recorded — by the owner (`POST /v1/billing/invoices/{id}/vds-certificate`)
  or by ops (**`billing.record_vds_certificate {invoice_id, certificate_number, certificate_date}`**). It is **never dunned**. The tax summary lists `certificates_pending` per month: chase them
  before filing (s.50: the adjustment needs the certificate, within 6 tax periods).
* **Refunds = credit notes**: refund on the provider (bKash merchant portal / Stripe dashboard) first, then record it with **`billing.record_refund {invoice_id, amount_minor, reference, reason,
  off_platform?}`** (dangerous). It issues a numbered credit note (BD: Mushak-6.7 fields: original invoice number and date, nature, VAT effect pro rata; the recipient's BIN is flagged when the
  VAT effect exceeds Tk 5,000; the seller line is Lumetrix's with the regime's registration and its ABN, as on the invoice, plus the collection agent's line only when `bd_collection_agent` is set — ADR-0028). bKash refunds are refused after `bkash.refund_window_days` (60) or beyond `bkash.max_partial_refunds` (10) unless `off_platform: true` (a bank transfer).
  Invoices paid net of VAT withheld at source are refused (`vds_refund_manual`): refund with the adviser off the system. A refund never deducts fees from the customer.

### 10.2 Revenue by settlement account and holder (Owletly's own revenue)

`GET /ops/v1/billing/revenue?from=YYYY-MM-DD&to=YYYY-MM-DD[&reporting_currency=USD&holder=lumetrix&account=bkash|nagad|stripe&currency=BDT][&format=csv]` (permission
`ops.billing.read`; read-only operators have it). Two levels that always add up (founders, 2026-12-02). Since 2026-12-22 (D-1675, ADR-0028) there is **one holder**,
`lumetrix`: `holder=patihash` answers 400 `validation_failed` (fix old bookmarks); the holder level is one row per currency (BDT = bKash + Nagad, AUD / USD = Stripe).

**Period** (since 2026-12-12, BUG-0548; per rail since ADR-0028): `from` / `to` as dates (`to` exclusive; default the current month) are calendar days **in each rail's filing time zone**
(Bangladesh rail: Dhaka time, international rail: Sydney time), the zone its months are counted in, so each rail's figures run from its own midnight to its own midnight and
a month report (and `billing.close_month`) shows that rail's month exactly. RFC 3339 times (`2026-11-01T00:00:00Z`) are the same instants on every rail:
then a payment just after midnight in Dhaka can show as a row of the next month. Use dates for month-end reporting.

| Settlement account | Holder | Rail (regime, filing zone) |
|---|---|---|
| bKash merchant account (`bkash`) | **Lumetrix** (`lumetrix`) | Bangladesh rail (BD VAT, Asia/Dhaka) |
| Nagad merchant account (`nagad`) | **Lumetrix** | Bangladesh rail |
| Stripe account (`stripe`) | **Lumetrix** | international rail (AU GST, Australia/Sydney) |

* **Per account and per holder** × currency (× plan × month in the rail's time zone): invoiced (issue date), collected (payment date: the cash that reached the account), VAT withheld at
  source, tax collected, refunded (credit-note date; a refund leaves the account that collected the invoice), outstanding (at the period end) and **net revenue excluding VAT / GST**.
  A voided invoice: voided in its own month it never counts; voided in a later month it counts in its issue month and is reversed (`voided_*`) in the month voided. A period that ends
  inside a month is reported as at its end: an invoice voided after it still counts there (and is outstanding at its end), and the void is reversed in the period it falls in (BUG-0548).
  `collected + vat_withheld` = the paid invoice totals; output tax is the holder entity's liability, never revenue, and is reported per holder (never split by account). Holders are different
  legal entities: they are **never netted**. An unpaid invoice sits under the account it was last offered on and may move to its holder's other account when paid.
* **Reconciliation**: `reconciliation.balanced` must be true (CSV: the `reconciliation` row says "Balanced: N checks"). It proves detail rows → accounts → holders → currencies and the
  converted accounts → holders → total. **Not balanced** is a defect: report it to the billing team (an incident if month-end reporting depends on it); never adjust figures by hand.
* **Total in a reporting currency** (`reporting.currency`, default USD): a **management view (not statutory)**, converted per account × currency at the latest rate of the platform FX table on
  or before the end date and summed upwards (`total.by_account` → `total.by_holder` → total, exactly). The rates used (value, date, source) are listed. A currency without a rate is **left out and named** (`complete: false`, `missing_currencies`): set the rate and reload.
* **FX table**: **`billing.set_fx_rate {from_currency, to_currency, rate, as_of, source, note?}`** (global, audited with before / after; a second entry on the same date corrects it);
  **`billing.list_fx_rates {currency?}`**. Use a citable source (Bangladesh Bank reference rate, RBA, the bank statement) and enter month-end rates before month-end reporting.
* **MRR / ARR per holder** (current paid-up and dunning subscriptions, yearly / 12; net figures exclude the tax of each subscription's latest invoice). MRR has no account: a Bangladeshi merchant
  chooses bKash or Nagad at every payment.
* **Tax summary for filing support**: `GET /ops/v1/billing/tax-summary?from&to[&holder&country][&format=csv]` — per regime (holder always `lumetrix`; bKash and Nagad together under the BD regime), code, currency and month: taxable value and output tax of
  invoices issued, tax on invoices paid, VAT withheld, certificates pending, credit notes, voids and net tax (output tax − credit-note tax − voided tax). An invoice voided in a later month,
  or after the period ends, stays in its issue month and is reversed in the month of the void (`voids`, `voided_taxable_minor`, `voided_tax_minor`; CSV `voids`, `voided_taxable`,
  `voided_tax` before `net_tax`), so a filed month never changes; one voided in its own month counts in neither (the revenue report's rule, P2-08 / D-1442; BUG-0990). Columns:
  [tax.md](tax.md). It is **not a return**: the adviser files Mushak-9.1 (monthly, 15 days after the month —
  restored 14 Oct 2026) and the BAS.
* **Income-tax note (R23)**: the ITES income-tax exemption is reported to require income received by **bank transfer**: sweep the bKash **and Nagad** collection balances to the owner's bank account promptly
  and keep the transfer records (counsel Q12). Keep Bangladeshi financial records **12 years** (R16): billing never deletes invoices or credit notes.

### 10.3 bKash collection rules for Owletly's subscription (research, not legal advice)

From [`kb/legal/bangladesh-payments-and-bkash.md`](../legal/bangladesh-payments-and-bkash.md) §3: collection is a **pay link per cycle** (`bkash.collection_mode = pay_link_per_cycle`):
the merchant authorises **every** payment with wallet number, OTP and PIN on bKash's page; nothing is debited automatically and Owletly makes no charge attempts of its own. The console shows this
(`collection_notice`, English and Bangla). bKash's auto-debit products (Subscription Payment, Direct Charge) need enablement on the team's account, fixed amounts and counsel first (Q2, Q6).
An optional cap `bkash.max_payment_minor` refuses larger pay links (422 `payment_amount_over_limit`); otherwise bKash's own limit errors are shown as returned.

### 10.4 Nagad for Owletly's subscription (Owletly's Nagad merchant account, 2026-12-02)

Bangladeshi merchants pay each Owletly invoice by **bKash or Nagad**, their choice on the billing page (one pay button per usable wallet; `pay_providers` in the subscription) or on the pay link
(`?provider=nagad`). Both are settlement accounts of **Lumetrix** (ADR-0028); the invoice, its number, the issuer `Lumetrix · Owletly team` (B-01, D-1218) and the BD VAT rules are the same whichever wallet pays.

* **Set up**: billing → Settings → global → `credentials.nagad` (`merchant_id`, `merchant_number`, `merchant_private_key`, `pg_public_key`; masked; `base_url` operator-only) for Owletly's Nagad
  merchant account; `mode` follows billing's `mode` and `billing.live_mode`. Until complete, Nagad shows `ready: false` (`credentials_missing`) outside simulator mode and is not offered; health
  shows `nagad_configured` and `bd_pay_providers`. **Early warning (P3-13, D-1098, 2026-12-07; replaces D-551's "neither"):**
  outside simulator mode health is degraded as soon as **either** switched-on wallet (`billing.provider.<name>.enabled`)
  lacks credentials, and `bd_wallets_missing_credentials` names it; switch a wallet off on purpose to silence it.
* **Callback**: Nagad returns the payer to the billing return link (or `/hooks/billing/nagad?t=…`) with an unsigned `payment_ref_id`; billing pulls the payment from Nagad before applying it.
* **Kill**: flag `billing.provider.nagad.enabled` off (global or per tenant): Nagad is no longer offered; bKash still is. Both off → 503 `payment_provider_unavailable` (no invoice is issued for
  a purchase).
* **Refunds**: made in the Nagad merchant panel, recorded with `billing.record_refund` (a credit note; the credit note's `account` is `nagad`). No refund window is enforced until an operator sets
  `nagad.refund_window_days` from Nagad's confirmed rules (`nagad.source_note`, `verified_by_adviser` stays false until counsel signs off).
* **Not researched**: Nagad's merchant terms, fees, limits, settlement timing and refund rules for Owletly's account (and which Bangladesh-registered entity may hold it: a collection agent for Lumetrix, ADR-0028 / CF-01) — ask Nagad and counsel before going live (founders' questions in the report).

### 10.5 Card contingency for Owletly's subscription (Flow A; dormant since 2026-12-03)

The subscription side of the Bangladesh card contingency (D-586; design [`billing.md`](../architecture/modules/billing.md) §3.10; research
[`stripe-bd-cardholders.md`](../architecture/integrations/stripe-bd-cardholders.md)). Switch: `billing.bd_card_contingency` (section 3.3, step 4). While it is on, a
Bangladeshi workspace may pay its Owletly subscription by Visa / Mastercard on Stripe's hosted page (SAQ A: no card data reaches Owletly). Paying by card **moves the
subscription to the card rail** — it is never a way to pay a BDT invoice:

| | Before (Bangladesh rail) | On the card rail |
|---|---|---|
| Issuer and holder | `Lumetrix · Owletly team`; holder Lumetrix (since ADR-0028; patiHash before 2026-12-22) | **`Lumetrix · Owletly team`**; holder Lumetrix |
| Account, currency | bKash / Nagad merchant accounts, BDT | Stripe account (team, Lumetrix), **USD** (`bd_card_contingency_currency`) |
| Collection | an invoice and pay link per cycle, Owletly-run dunning | Stripe Billing renews and retries; the same grace / suspension clock as every card subscription |
| Invoice numbers | `OWL-BD-<fiscal year>-…` | `OWL-INT-<calendar year>-…` (mirrored from Stripe's verified invoices) |
| Tax | BD VAT (Mushak-6.3) | AU GST as an export to an overseas business: `GST_EXPORT` 0 % only with a declared business, its BIN and no Australian establishment (or an operator review); otherwise the purchase is **held** (422 `tax_review_required`). Not tax advice: ADR-0022 G3 / legal Q14 |
| Revenue report | account bKash / Nagad, holder `lumetrix` (BDT row) | account `stripe`, holder `lumetrix` (`GET /ops/v1/billing/revenue`); the levels reconcile |

**Before going live** (the counsel gate): counsel's answers on Lumetrix's possible Bangladeshi tax exposure (legal §8 Q14, decision report P1-16 — since ADR-0028 the written
agreement with any Bangladesh collection agent rather than a patiHash–Lumetrix one), the Bangladesh Bank limits on card payments by a business to a foreign SaaS and the VAT the buyer's bank deducts (legal §4.8);
then record the clearance (`bd_card_contingency_counsel_cleared: true` with a reason). Without it the switch is refused in live mode and billing does not offer
the card. Run section 9's Flow A row in Stripe test mode with a Bangladeshi test workspace first (checkout → adoption → renewal → failed renewal → cancel →
return). Make sure the Billing endpoint listens to `invoice.payment_action_required` (section 4): since 2026-12-03 Owletly tells the owner when a renewal needs 3-D
Secure and links Stripe's hosted invoice page (next paragraph). Whether Lumetrix's Stripe dashboard should **also** "Send a Stripe-hosted link for customers to
confirm their payments when required" (Billing → Subscriptions and emails) is the founders' question Q-F4 (a second, Stripe-branded e-mail to the same owner).

**A card renewal needs the owner's confirmation (3-D Secure; any Stripe-rail workspace, BUG-0567).** The issuer asked the cardholder to authenticate an off-session renewal: the card
works, Stripe cannot finish without the owner. Billing pulls the invoice from Stripe (never trusting the event alone), marks the mirrored invoice `action_required` with Stripe's hosted
invoice page as `action_url`, and the owner sees it: a notice "Confirm your card payment" with the link, the billing banner (its pay button opens the link), **Pay** on the invoice
(redirects to the link, not the card portal), and every dunning reminder until it is confirmed (the usual past-due → grace → suspension clock runs meanwhile, from `invoice.payment_failed`).
When the owner confirms, Stripe sends `invoice.paid` and everything clears. Ops: if an owner says "my card was charged twice" or "I confirmed but Owletly still says overdue", run
`billing.sync_from_stripe` for the tenant and look at the invoice's dunning record `action_required`; a link is only stored if it is `https` on `stripe.com` in live mode (a refused link is
logged "refusing a provider invoice action link"). In simulator mode, `Renew(…, "action_required")` on the Stripe simulator produces it (TEST page kind `invoice`).

| Situation | Do this |
|---|---|
| A merchant says the card is refused | the card must be enabled for international online payments and within its Bangladesh Bank limits — the merchant's bank decides, not Owletly or Stripe; the merchant can still pay BDT invoices by the wallet that is on |
| 422 `tax_review_required` / `tax_profile_required` on a card purchase | the merchant adds Billing → Tax details: business status and **BIN** (and declares no Australian establishment). A non-business that should be accepted: action `billing.review_tax_profile {note}` after checking the evidence |
| The merchant paid on Stripe but the workspace is still on bKash / Nagad | nothing was adopted yet (lost webhook): run `billing.sync_from_stripe` for the tenant (the tenant's **Billing** panel offers **Sync from Stripe** while its card checkout is unadopted, `checkout_pending`, BUG-0991) — since 2026-12-12 it pulls the latest card checkout's session and adopts its subscription (outcome `active`; `pending` while it is unpaid; BUG-0572). Otherwise the merchant opens the return link again (the session is pulled), or resend the event from Lumetrix's Stripe dashboard (Developers → Events); an older checkout paid after a newer one was opened is adopted by its own webhook. Money is never dropped: a completed checkout is adopted even after the switch was turned off |
| An overdue BDT invoice was voided `superseded_by_card` | expected: the card subscription started that day and covers the period; Owletly forgave the days between the BDT period start and the card start |
| The merchant wants to buy **modules** by card (not a ladder plan) | since 2026-12-11 the configurator sells them on the card too while the contingency is offered: Billing → Modules with the card chosen (`POST /v1/billing/subscription/modules {modules, provider: "stripe"}`; quote with `POST /v1/billing/quote {…, provider: "stripe"}`): the same evidence and export tax as a plan, a Stripe checkout, then the workspace is on the card rail with those modules (USD). Later module changes update the card subscription in place; with the switch off they answer 503 `card_contingency_off` |
| The merchant wants to pay by bKash / Nagad again | cancel the plan (Billing → cancel; ends with the paid card period); the workspace returns to the Bangladesh rail automatically (free plan) and buys again with a wallet. Audit `billing.card_contingency.ended` |
| The switch was turned off | new card purchases and card plan changes answer 503 `card_contingency_off`; running card subscriptions continue, renew and can be cancelled |
| Who is on the card rail | the contingency panel's `billing.card_rail_workspaces` / `card_rail_by_status`; per workspace `on_card_rail`; audits `billing.card_contingency.checkout` / `.adopted` / `.ended` |

### 10.6 Refunds, module changes and month-end rates (billing 0.3; P2-09, P2-08)

**Money paid twice is refunded** (P2-09 option 1, D-1060; design [`billing.md`](../architecture/modules/billing.md) §3.12). Each captured payment Owletly was not owed —
a second wallet capture on a closed invoice, a payment of an upgrade invoice voided because its period renewed, a duplicate card subscription — is one row of
`billing.payment_refunds` (`refund_due` notice to the owner) refunded by job `billing.refund` on the provider that took it, by the provider's own payment id
(bKash: the paymentID, not the trxID shown as `payment_ref`). A credit instead of a refund needs **the merchant's written request**.

| Situation | Do this |
|---|---|
| See what is owed | `billing.list_refunds {status?}` (global; `pending`, `failed`, `manual_required`, `refunded`, `credit_requested`); the owner sees `GET /v1/billing/refunds` |
| `manual_required` — Nagad (no refund API), above `refunds.max_auto_minor` (Tk 50,000, US$500, A$750) or flag `billing.auto_refund` off | refund it in the provider's merchant panel, then `billing.resolve_refund {refund_id, resolution: refunded, reference: <the panel's refund id>}` |
| `manual_required` whose `failure` says "bkash may have made this refund, but its answer was lost" (since 2026-12-18, BUG-1002) — the refund call failed after it may have reached bKash (a timeout, a dropped connection, a 5xx), or bKash answered and the outcome could not be recorded (a failed write, the core killed mid-refund) | bKash takes no idempotency key, so Owletly never sends it again by itself. **Look in the bKash merchant panel first**: if the refund is there, `billing.resolve_refund {refund_id, resolution: refunded, reference: <bKash's refund trx id>}`; if not, `resolution: retry`. When bKash did answer, the core log line "the provider made a refund but it could not be recorded" carries its refund id |
| `billing.resolve_refund … retry` answers 409 `refund_in_flight` | a provider call for this refund is under way, or ended less than 5 minutes ago without its outcome recorded: do nothing; the refund job tries again after 5 minutes (a bKash refund then waits as `manual_required` as above, a Stripe one is sent again with the same idempotency key) |
| `failed` — the provider refused | read `failure`; fix the cause (a provider outage, credentials) and `billing.resolve_refund {refund_id, resolution: retry}`, or refund it in the panel and record it as above. A bKash refund row created before 2026-12-08 has no `provider_payment_id` and may keep failing (it was refunded by trxID): refund it in the bKash merchant panel and record it |
| The merchant asks in writing for a credit instead | `billing.resolve_refund {refund_id, resolution: credit, written_request_ref: "<email date / ticket>"}` |
| Stop automatic refunds (incident) | flag `billing.auto_refund` off: every new refund waits as `manual_required` |

**Module changes** (§3.11): an upgrade invoice still open when its period renews is voided (`void_reason` `period_ended`); if the owner pays the old link anyway, the
money is owed back as above and the module is **not** added (the new period was priced without it) — the owner adds it again from the configurator. An operator
pausing a module's sale (`catalog.modules[].availability: coming_soon`) or removing it never blocks the renewals of workspaces holding it; they keep it at its price
until they drop it. On the card rail a module removed "at the period end" keeps working to that end even when the owner adds another module later; a declined
module change can be retried at once after the card is fixed.

**Month-end rates** (P2-08, D-1095; §3.13): job `billing.fx_fetch` proposes the month's RBA and Bangladesh Bank rates; after the month ends a person approves them
(`billing.review_fx_rates {month, decision: approve | reject, note}`), then closes the month (`billing.close_month {month, note}`, dangerous).

| Close refused with | Do this |
|---|---|
| `month_not_ended` | wait until the month has ended in every holder's time zone and in UTC: 00:00 UTC on the 1st (10:00 or 11:00 in Sydney, 06:00 in Dhaka). Approving the rates waits for the same instant, and the Month-end panel shows the month as running until then (BUG-0548) |
| `rates_not_reviewed` | approve or reject the month's proposals (`billing.list_fx_proposals {month}`) |
| `rates_missing` / `rates_stale` | the month has no approved rate of its own for a currency (a rate dated in the month, or the proposal approved for it) (the fetch failed — job warnings `fx_source_changed`, `fx_stale` — or the proposals were rejected): `billing.fetch_fx_rates {month}` and approve, or enter the published month-end rate by hand with `billing.set_fx_rate {from_currency, to_currency, rate, as_of: <a day of the month>, source, note}` |
| `revenue_unbalanced` | a defect: report it, do not close |

A closed month never changes: its rates are frozen, and an invoice voided later is reversed in the month it is voided (revenue figures `voided_*`).

### 10.7 Action tokens (billing 0.4, 2026-12-11; ADR-0027, D-1124; prices approved D-1130 to D-1136)

Owletly's metered services (customer conversations answered by the agent — an **auto-reply**, 3 tokens, when only rules and
templates answered, an **AI chat**, 15 tokens, when an AI model wrote a reply; one customer, up to 24 hours or 20 replies, charged
at the highest type used, never both: founders, 2026-12-12 — WhatsApp template messages, full Shield checks, live sessions beyond
the free one a month; later confirmation calls, SMS (8 tokens in Bangladesh) and AI drafts, listed as coming soon)
are paid in prepaid **action tokens**: one balance per workspace, spent in the order free start → ops grants → plan → packs. Tokens
pay only for Owletly's own services: never money, never transferable, no cash value (D-587). Design: [`billing.md`](../architecture/modules/billing.md)
§3.14; prices: [`pricing-v2.json`](../product/pricing-v2.json) (**approved** by the founders on 2026-12-11 and fixed by them on 2026-12-12; [`pricing.md`](../product/pricing.md) §8, §8.1).
Order taking, checkout, stock sync and the basic fraud check never use tokens, whatever the balance. Unused plan tokens roll over
once (up to one month's allowance, spent first, then they end); packs last 365 days; an untouched pack is refundable within the
catalogue's window (`refunds.unused_pack_refund_business_days` in [`pricing-v2.json`](../product/pricing-v2.json); 3 business days
by default). **The alpha charges nothing** (its admin-only plan never buys) and **neither does the pilot while
`catalog.pilot.charging` is off** (CF-24); in test mode only sandbox money moves.

| Situation | Do this |
|---|---|
| Start metering (alpha) | setting `tokens.mode` = `shadow` (globally, or per workspace in ops → settings → billing for that workspace): metered, shown and warned about, **nothing refused**. Alpha workspaces then get 100,000 tokens a month; the first metered call of a workspace gives its products' Free start tokens |
| Enforce for a workspace (a pilot, after the counsel items CF-T1 to CF-T4) | `tokens.mode` = `enforce` for that workspace only. At zero conversations already paid for keep answering; a new conversation is answered with auto-replies (templates, no AI model) while the balance pays 3 tokens, then gets a holding reply and goes to the team; WhatsApp templates outside the 24-hour window pause (a person's send answers 422 `tokens_exhausted`), template broadcasts do not start and confirmation calls go to the manual call queue (once calls are metered); orders, checkout, stock sync and the basic check never stop, and a running live session is never stopped (its shortfall is a debt) |
| A merchant asks why a conversation cost 15 tokens (or 3) | `billing.token_statement` (or the merchant's Billing → statement): a conversation's rows share one action id `msg:<inbound>` and carry `billed` (`auto_reply` or `ai_chat`); an AI chat that began as an auto-reply has an auto-reply row (3) and a row marked `upgrade` (12): 15 in all, never 18. The inbox shows the same label (`billed_type`). A conversation is an AI chat only when an AI model wrote one of its replies; the AI model runs only with closer's `llm_enabled` on |
| `auto_reply` charges fail with "unknown action" in the logs | the workspace or the platform has a stored `pricing` override saved before the 2026-12-12 fixes (it has no `auto_reply` and the old SMS price): template conversations then go unmetered (closer fails open). Remove the override in ops → settings → billing (the default is `pricing-v2.json` v2.2) or add the action to it, recording the founders' approval |
| Stop metering now (incident) | flag `billing.tokens_metering` off (global or per workspace): every action proceeds free. One action only: flag `billing.meter.<action>` off, or add it to `tokens.unmetered_actions` |
| A merchant is out of tokens and should not be | `billing.grant_tokens {tokens, kind: compensation \| goodwill \| pilot, reason}` (tenant). Above 50,000 tokens (counting the operators' other grants to the workspace in the last 24 hours) it waits: a **second** operator runs `billing.approve_token_grant {request_id, decision: approve}` (`billing.list_token_grants` lists them) |
| A grant or a Free start was wrong | `billing.adjust_tokens {bucket_id, tokens: -n, reason}` (dangerous; removals only, never below zero: tokens are added with `billing.grant_tokens`). Find the bucket with `billing.token_statement`. The merchant's own statement shows "Owletly team" and a neutral reason, never your name or your reason |
| A merchant wants an **untouched** pack refunded (D-1133) | the owner asks in the console (`POST /v1/billing/tokens/buckets/{id}/refund`) or writes to support: run `billing.refund_pack {bucket_id, reason: "owner's email <ref>"}` (tenant; find the bucket with `billing.token_statement`). It works only while **no token of the pack was used** and within **the catalogue's window** (`refunds.unused_pack_refund_business_days`; 3 business days by default, BUG-1080) of the payment, counted in the workspace's country and time zone from the next day (Bangladesh Sunday to Thursday, elsewhere Monday to Friday, less `pricing.refunds.public_holidays`); else 422 `pack_used` or `refund_window_passed`. The tokens leave at once; the refund (reason `pack_unused`) runs by job `billing.refund`: bKash and Stripe by API; **Nagad: refund in the Nagad merchant panel, then `billing.resolve_refund {refund_id, resolution: refunded, reference}`**. The credit note is recorded when the refund completes (`billing.list_refunds` shows what waits) |
| Keep the Bangladeshi refund calendar | add the year's public holidays to `pricing.refunds.public_holidays.BD` (`YYYY-MM-DD`, ops → settings → billing → pricing; an edit of `pricing` other than prices keeps it approved only if you record the approval again: ops.md §9.1). Empty = only the Friday-Saturday weekend is skipped |
| A merchant wants a used pack refunded | packs are not refundable except where the law requires (and an untouched one within the catalogue's window, above): refund on the provider (bKash / Stripe; Nagad in its panel), then `billing.record_refund` on the pack's invoice — the refund follows its amount: its net buys back the tokens it paid for at the pack's price (at most what is left) and reverses that much deferred revenue; a refund beyond the unspent value (tokens spent, a pack expired) reverses revenue already recognised (the revenue report's `revenue_reversed_minor`). A partial goodwill refund therefore keeps the rest of the pack |
| Put a pilot on a plan's tokens | `billing.set_tiers {tiers: ["keeper"], reason}` (no fee: an operator's tiers are never charged; the workspace buys tiers itself in Billing, at 50 % for 6 months once pilot charging starts, D-1136) |
| A workspace bought product tiers | it holds them as subscription items `tier_<tier>` (ops → tenant → billing; `extra_seat` with a quantity); invoices carry one line per tier; renewals, dunning and refunds as for modules. A dearer change starts at once with a prorated `upgrade` invoice, a cheaper one at the period end. Plan tokens follow the tiers (`billing.token_statement`); a product dropped falls back to its Free start |
| Rolled-over plan tokens | at each plan period end the expiry job carries the unused plan tokens (at most one month of the plan held) into a `rollover:` bucket that ends with the next period; the rest expires. Audit `billing.tokens.rolled_over`. Tokens of a paid period carry their share of the plan fee as deferred revenue (the revenue report's `tokens.deferred_in_minor`) |
| Map every workspace's subscription onto tiers | `billing.migrate_to_tiers {dry_run: true}` to see the changes, then without `dry_run` (the hourly job also maps new and changed workspaces) |
| Health `pricing_invalid` | the `pricing` setting breaks a rule (field list in the error): token endpoints, pack checkout and tier quotes answer 503 and metering fails open; v1 billing is unaffected. Fix the setting (or reset it to the default) |
| Charges "fail open" in the logs | billing could not meter (database, settings); the actions proceeded and the charges were queued (job `billing.tokens_retry`, applied once). Beyond `tokens.daily_fail_open_cap` (3,000 tokens per workspace and day) an enforcing workspace is refused |

Buying a pack (owner, console Billing → Action tokens, or `POST /v1/billing/tokens/packs/{code}/checkout {provider}`): an invoice of
kind `tokens` from "Lumetrix · Owletly team", tax-inclusive, paid by **bKash or Nagad** in Bangladesh (Nagad only for Owletly's own
billing, D-1123) or by card elsewhere; the tokens arrive when the payment is verified (pull-to-verify, as every invoice). An unpaid
pack invoice is voided after `checkout_invoice_ttl_days`. Packs are on sale only while the workspace's tokens are metered (422
`tokens_not_metered`) and, with real money, only at approved prices (recorded since 2026-12-11; an unapproved edit in Ops →
Pricing brings back 422 `pricing_not_approved`, and the same gate refuses paying an open pack invoice). Pilots pay list price.
Migration 0073 removed `pricing` overrides stored before the approval (their values are in the audit log, action
`billing.settings.pricing_superseded`): re-apply an edit only on purpose. Revenue: packs are deferred revenue until spent (usage revenue) or expired
(breakage); the ops revenue report shows the liability per holder and settlement account (`tokens`).

## 11. Health, metrics and troubleshooting

**Health**: ops → Modules → payments / billing (`GET /ops/v1/modules`). `payments` is **degraded** when an attempt is overdue more than 15 minutes or a webhook is `failed`; details show `integrations_mode`,
`platform_stripe_configured`, `platform_stripe_mode`, `live_mode_allowed`, `providers_killed` and counts (`open_attempts`, `overdue_attempts`, `review_attempts`, `pending_refunds`, `failed_webhooks`, `open_disputes`; `review_attempts` since 2026-12-19, BUG-1006: open attempts held for review because the provider's record says money was taken for another amount or currency, or without its amount, which degrade health until resolved: see the `payments_amount_mismatch_total` row below; the webhook that reported such a record is `processed`, not `failed`, so it does not keep health degraded after the review).
`billing` details show valid settings, provider configuration (degraded in live integration mode without credentials), subscription counts per status, MRR per currency and the last sweep report.

**Metrics** (Prometheus, `/metrics`): `payments_attempts_created_total{provider,purpose}`, `payments_attempts_finished_total{provider,status}`, `payments_webhooks_total{provider,result}`,
`payments_refunds_total{provider,status}`, `payments_provider_errors_total{provider,op}`, `payments_amount_mismatch_total{provider}` (**alert on any increase**), `payments_late_captures_total{provider}`;
`billing_invoices_issued_total{rail,kind}`, `billing_invoices_paid_total{rail}`, `billing_payments_failed_total{rail}`, `billing_webhooks_total{provider,outcome}`,
`billing_subscription_transitions_total{to}`, gauges `billing_subscriptions{status}` and `billing_mrr_minor{currency}`. No dashboard or alert rule ships yet.

**Why a provider cannot take a payment** (`reason` in `GET /v1/payments/providers`, shown in ops per tenant; the first failing, in this order):

| `reason` | Meaning | Fix |
|---|---|---|
| `not_in_country_pack` | the workspace's pack does not offer this provider (stripe in Bangladesh, bkash elsewhere) | by design; only a different country pack changes it |
| `contingency_off` | SSLCommerz in a Bangladeshi workspace while `payments.bd_card_contingency` is off (listed unavailable; enabling it, saving its credentials and paying are refused 422 `provider_unavailable`) | by design until an operator switches the contingency on (sections 3.2 and 3.3) |
| `provider_killed` | the kill flag is off (global or this tenant) | section 8 |
| `disabled_for_tenant` | not in the merchant's `providers_enabled` | merchant enables it (section 3 or 4) |
| `credentials_missing` | bKash, Nagad or SSLCommerz credentials incomplete | merchant saves the values (bKash four, SSLCommerz `store_id` and `store_passwd`) |
| `platform_not_configured` | the team's Stripe platform keys are absent (global settings) | ops, section 4 |
| `onboarding_incomplete` | the connected account cannot take charges yet | merchant finishes Stripe onboarding; `payments.sync_connect_account` |
| `disconnected` | the merchant disconnected Stripe | reconnect |
| `reconnect_required` | the stored Stripe account is not the merchant's own full Stripe account (for example an Express account made in testing before 2026-12-03); Owletly never charges on it (D-587). With `last_error = account_other_environment`: the account was recorded in the other environment (a Stripe account while payments are simulated, or a simulated one while they run on Stripe; BUG-0493), in either mode, or in Stripe's other mode and Stripe does not know it under the current keys (a merchant onboarded while the platform keys were test keys, after ops switched them to live; BUG-1005) | the merchant clicks **connect** again (section 4), which replaces it |
| `live_mode_gated` | live credentials with the live flag off | section 5 (do not rush it) |

**Error codes you will see**: 503 `provider_disabled`; (contingency, 2026-12-03) 422 `amount_out_of_range` (a card payment through SSLCommerz outside 10.00 to 500,000.00 BDT, refused before any call), 422 `counsel_not_cleared` (ops refusing to switch `billing.bd_card_contingency` on in live mode) and 503 `card_contingency_off` (a card purchase or plan change while it is off); 422 `provider_unavailable`, `provider_not_ready` (with `reason`), `amount_mismatch` (client amount differs from the order's due; never trusted),
`nothing_due`, `idempotency_key_reused`, `refund_exceeds_captured`, `payment_not_refundable`, `payment_live_gated`; 409 `refund_in_progress`, `already_paid`; 400 `card_data_rejected` (a card-like number in a path or query).

| Symptom | Likely cause | Check |
|---|---|---|
| Webhooks rejected (`result="rejected"`) | wrong `OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET`, API-version mismatch, or a proxy changing the body | the variable's presence and last four on the System page (`GET /ops/v1/credentials`), the endpoint's version in Stripe, `payments.webhook_events` |
| A merchant's Stripe card says "Stripe no longer finds this account … Contact Owletly support" (`last_error = not_found`; the card offers no setup button for it, BUG-1003) | Stripe answers 404 for the stored connected account in the mode in use: it was deleted at Stripe (for example the platform's test data was deleted in the Stripe dashboard). In simulator mode this does not last: the next status pull restores the account from the workspace's row. **Connect Stripe does not replace it**: it reuses a same-mode account, so its onboarding link fails with `not_found` too | `payments.sync_connect_account` for the tenant (it fails `not_found` again). A merchant with another Stripe account of its own can **Disconnect**, then **Link an existing account** (when linking is set up, section 4). Otherwise there is no self-serve or ops action yet: escalate to engineering |
| Attempts pile up `requires_action` | shoppers abandon, or returns are not arriving (wrong `return_base_url`) | `return_base_url` is owletly-core's public URL; the expire job closes them after `attempt_ttl_minutes` |
| An SSLCommerz payment is "paid" at SSLCommerz but Owletly shows `requires_action` | the IPN and the return were lost or `verify_sign` failed (401), or the validation did not match | the reconcile job pulls within 5 minutes (`payments.reconcile_pending`); check `payments_webhooks_total{provider="sslcommerz"}`, that the IPN listener is set in the merchant's panel and that `return_base_url` is owletly-core's public URL; a changed `store_id` while attempts were open makes the pull ask the new store (the old store's panel has the payment) |
| An SSLCommerz refund stays pending | SSLCommerz completes refunds asynchronously (5–7 working days to the customer) and has no refund webhook | the reconcile job asks every 5 minutes; `cancelled` at SSLCommerz = failed, refund again; a manual refund (audit `payments.refund.manual_required`) is confirmed in Owletly with SSLCommerz's reference (section 3.2 step 8) |
| `payments_amount_mismatch_total` increases | a provider record differs from the attempt (currency or amount): the payment is **not applied**. An open attempt whose record says money was taken (for another amount, or paid without its amount: a wallet query with no usable amount) is held for review once (`failure_code amount_mismatch`, audit `payments.attempt.needs_review` with the provider's status and amounts, health `review_attempts`); the expire and reconcile jobs leave it alone and a cancel pulls it first (422 `amount_mismatch` while the money is still taken), so the metric counts it once (BUG-1006). A record that took no money (unpaid of another amount, or Stripe's `no_payment_required`) holds nothing: it is counted each time it is pulled (`payments.reconcile_provider` reports it as `mismatched`) until the attempt expires as usual | the attempt detail and its `payments.attempt.needs_review` audit entry; compare with the provider's merchant panel. The hold ends by itself when the provider's record agrees (a pull applies it: `payments.reconcile_provider` or the merchant's sync) or when the merchant refunds the payment in full in the provider's panel (the next pull or cancel closes the attempt as `failed`, audit `payments.attempt.review_closed`). Otherwise settle the other amount with the merchant (refund, or accept it against the order outside Owletly), then close it with `payments.resolve_review {attempt_id, reason}` (dangerous: confirm; pulls first, closes it as `failed` with the reason, audited; nothing is refunded or voided). Never mark it paid by hand |
| Invoice paid at the provider but `open` in billing | lost webhook, or the amount differed (a `payment_failed` record with `amount_mismatch`), or the invoice was voided meanwhile (money recorded on the voided invoice with a `payment_unapplied` notice) | invoice detail, `billing.sync_from_stripe`, then `billing.mark_invoice_paid` with the reference |
| A tenant was suspended by mistake | a billing suspension for an unpaid invoice that was actually paid outside the rail | `billing.mark_invoice_paid`, or `billing.reactivate_tenant`; then fix the cause |
| A plan purchase answers 422 `tax_profile_required` / `tax_review_required` | the tax invoice needs the buyer's details, or a consumer abroad is held | the merchant adds Tax details; for a consumer, `billing.review_tax_profile` (section 10.1) |
| An invoice's tax snapshot warns "provider charged …" | the Stripe subscription carries an old tax rate (rate or price-basis change) | update the subscription's tax rate in Stripe or re-subscribe; the mirrored amounts are what Stripe charged |
| The revenue total says `complete: false` | no FX rate on or before the end date for a currency | `billing.set_fx_rate` for that currency, reload |
| 503 `tax_unavailable` on checkout or renewal | the tax engine's operator overrides are invalid (books setting `tax_rate_overrides`) | fix the override in ops (books → settings); no invoice is issued without tax data |

## 12. Limitations

* **Nothing live**: no sandbox run, no live credentials, four gates closed; the counsel items of ADR-0021 are open (tax per rail, revenue attribution across the two accounts, bKash subscription and platform terms, licensing,
  PCI confirmation, chargeback liability). Do not tell a merchant that cards or bKash payments work in production.
* bKash: no authorise / capture, no void, no payout API, no recurring (a pay link per cycle); Bangladeshi shoppers cannot pay by card **unless the dormant card contingency is on** (section 3.2; SSLCommerz has no dispute or settlement API, so chargebacks and payouts are handled in the merchant's own SSLCommerz panel).
* Stripe ladder-plan changes open a replacement checkout (module changes update the subscription in place since 2026-12-07). Resuming a cancellation clears it at Stripe in place since 2026-12-12
  (BUG-0440); in simulator mode the customer portal is a TEST page with nothing to manage, only a way back to the console (BUG-0492).
* Stripe Connect uses Accounts v1 controller properties, not Accounts v2; an existing account is linked by OAuth only when it is the merchant's own Standard account (section 4).
* Disputes evidence is handled in the merchant's own Stripe dashboard; there is no auto-drafted incident on provider error rate; `payments.webhook_events` has no retention job; a seeded demo attempt is unknown to the in-memory
  simulator (refunding it fails at the provider) — see [`payments.md`](../architecture/modules/payments.md) §12 and [`billing.md`](../architecture/modules/billing.md) §12.
* shield's advance delivery fee runs on payments since 2026-12-02 (section 7.1); only advances requested before then still finish on the deprecated `wallet` kind until
  `shield.migrate_advance_payments` moves them. The payments bKash adapter targets v1.2.0-beta (no Auth & Capture, which v2 offers; legal research R20).
* Tax and revenue limitations (only Bangladesh and Australia have regimes, stored books codes are not migrated on a rate change, nothing adviser-verified, the threshold monitor and return exports are not built): [`tax.md`](tax.md) §12.
* Billing tax: no Mushak-6.3 PDF rendering yet (the invoice API carries every field); credit notes are recorded, not executed on the provider; Stripe refunds are not mirrored automatically;
  existing Stripe subscriptions are not migrated when a rate changes; the customer country's own VAT / GST is never computed (reverse charge is the customer's) — see
  [`billing.md`](../architecture/modules/billing.md) §12.
