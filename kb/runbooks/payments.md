# Runbook — Payments and billing (bKash, Nagad, Stripe, subscriptions)

> Status: **Living** · Owner: Ops with the `payments` and `billing` module teams · Created 2026-12-02 · Design:
> [ADR-0021](../adr/0021-payment-providers.md) (accepted 2026-12-01), [ADR-0019](../adr/0019-country-packs.md), [ADR-0012](../adr/0012-integration-ports-and-simulators.md),
> D-057 (pull-to-verify), D-064 (kill switches) · Modules: [`payments`](../architecture/modules/payments.md) (Flow B),
> [`billing`](../architecture/modules/billing.md) (Flow A) · Flows: [`overview.md`](../architecture/overview.md) §6.5, §6.6, §10.7 · Tax per market, rate changes, new countries and filing support: [`tax.md`](tax.md) ([ADR-0022](../adr/0022-tax-per-market-country-locked.md))
>
> **Read first: nothing here moves real money today.** Everything runs in simulator mode, or against test-mode / sandbox credentials once someone supplies them.
> No run against bKash's sandbox or Stripe's test mode is recorded in the logbook, and every live rail is blocked on the ADR-0021 counsel items. Sections 3, 4 and 9
> are the procedures for the day those gates open; they are written so that the sandbox run itself (section 9) produces the evidence the gate asks for.

Contents: 1 The model in one page · 2 Simulator and the TEST page · 3 Enable bKash for a Bangladesh merchant · 4 Connect Stripe for an international merchant ·
5 Test versus live · 6 Webhook endpoints, secrets and rotation · 7 Day-to-day operations (reconciliation, refunds, disputes, settlements; 7.1 advance fees) ·
8 Kill flags and kill switches · 9 Sandbox run (the live gate) · 10 Billing: dunning, suspension, reactivation, manual reconciliation (10.1 tax on Sola's invoices, 10.2 revenue by settlement account and holder, 10.3 bKash rules, 10.4 Nagad) ·
11 Health, metrics and troubleshooting · 12 Limitations

---

## 1. The model in one page

| | Flow B — a shopper pays the merchant | Flow A — a merchant pays Sola |
|---|---|---|
| Module | `payments` (core tier, tenant-scoped) | `billing` (platform tier, always on) |
| Money goes to | the **merchant's own** account: its bKash or Nagad merchant account (Bangladesh; the shopper chooses) or its Stripe Connect connected account (elsewhere). Sola never holds it | the **team's** accounts: the bKash and Nagad merchant accounts (both held by **patiHash**; the merchant chooses at pay time) or the Stripe account (held by **Lumetrix**). Sola presents as one SOLA team; the entity names appear only as legal issuer on invoices |
| Credentials | the merchant's (bKash app key, secret, user, password; Nagad merchant id, number, private key, PG public key: tenant settings, masked) or Stripe Connect (the merchant's `acct_…` plus the team's platform key, global settings) | the team's platform credentials (global settings only, ops-managed, masked) |
| Rail chosen by | the tenant's **country pack**: `BD` → bKash and Nagad, both enabled by default (cash on delivery stays the default, no cards for Bangladeshi shoppers); every other country → Stripe | the pack's billing rail: `BD` → an invoice and pay link per cycle in BDT, paid by bKash or Nagad (`sola_managed`); other countries → Stripe Billing in USD or AUD (`provider_managed`) |
| Never accepted on | a client redirect: an attempt is paid only after a verified webhook or a server-side pull with matching amount and currency | the same rule |
| Posted to books | by event: Dr provider clearing / Cr customer advances; refunds, chargebacks and payouts reverse or settle it | not at all: Sola's own revenue is not booked in a tenant's books |

Card data never reaches Sola (SAQ A): card entry happens on Stripe-hosted pages. Sola stores provider ids and, for display, brand, last four digits and expiry.

Where things are: console **Payments** (`/payments`, tabs Transactions, Providers, Settlements, Disputes) and **Plan & billing** (`/billing`); ops → **Modules → payments / billing**
(settings, flags, actions, health), ops → **Tenants → a tenant** (subscription and payment providers), ops → **Overview** (billing counts and MRR). Public endpoints:
`/public/v1/payments/…`, `/public/v1/billing/…`; provider webhooks: `/hooks/payments/…`, `/hooks/billing/…` (section 6).

## 2. Simulator and the TEST page

`SOLA_INTEGRATIONS_MODE=simulator` (the default in dev, CI-style test runs and staging) resolves every payment provider name to the `payment` simulator. It mimics the provider it
stands in for (a `bkash` instance has bKash's capabilities: no authorise / capture, unsigned callbacks, execute-after-approval; a `stripe` instance has Stripe's:
recurring, Connect accounts, settlements). No outbound call is possible.

* **The hosted page is the checkout app's TEST page**, `<SOLA_PUBLIC_BASE_URL>/pay/sim/<token>` (dev: `http://localhost:5175/pay/sim/…`), clearly labelled TEST, with **Approve**, **Decline** and
  **Cancel** buttons. The same page serves shopper payments, Sola subscription invoices and Stripe Connect onboarding. Outside simulator mode the page API answers 404.
* The buttons make the simulator deliver **signed webhooks** (`X-Sola-Signature`, key derived from `SOLA_LINK_SECRET`) to `POST /hooks/payments/simulator` or
  `/hooks/billing/simulator` on the server itself, so the verify → persist → pull path is the one real providers use.
* The console and ops show a **TEST** badge wherever a provider's mode is not `live`.
* Tokens are self-describing: a simulator session survives a core restart (state such as refunds of an old attempt does not).

Demo flows (dev stack with the demo tenant "Dhaka Threads Ltd.", [root README](../../README.md) shows the commands): (1) a shopper opens a checkout link, chooses bKash, lands on the TEST page, approves →
the order is confirmed and paid, books shows Dr bKash merchant wallet / Cr customer advances; (2) staff refund the payment in the console → refund event, books reverse; (3) the owner opens **Plan & billing**,
chooses a plan, pays the invoice on the TEST page → plan active; (4) ops runs `billing.run_dunning` with `as_of` in the future on a tenant with an unpaid invoice to watch reminders, grace and suspension
(`as_of` is refused in production).

## 3. Enable bKash for a Bangladesh merchant (Flow B)

Preconditions: the workspace's country is `BD` (set at sign-up or when ops created the tenant); the merchant has its **own bKash merchant account** with tokenized-checkout credentials.
A workspace in another country gets 422 `provider_unavailable` for bKash by design.

1. **Merchant (owner or admin; permission `payments.manage`)**: console → **Payments → Providers → bKash → "bKash merchant credentials"**, enter `app_key`, `app_secret`, `username`, `password` and the
   environment (`test` for the sandbox; the dialog says live payments are switched on by Sola after the go-live checks, section 5). They are write-only settings: every later read shows `••••••••1234`. API: `PUT /v1/payments/settings`
   with `{"credentials": {"bkash": {"app_key": "…", "app_secret": "…", "username": "…", "password": "…", "mode": "test"}}}`; sending a masked placeholder back keeps the stored secret, `null` drops an
   override. `credentials.bkash.base_url` is operator-only (ops sets it for a fake or proxy; production uses bKash's endpoints).
2. **Enable**: the switch **"Take bKash payments at checkout"**, i.e. `POST /v1/payments/providers/bkash/enable`. It writes `providers_enabled` (validated against the pack) and creates the provider account row; event `payments.provider.connected`.
3. **Check readiness**: `GET /v1/payments/providers` → bkash `ready: true`, `reason: ""`. Otherwise `reason` is the first failing of the table in section 11.
4. **Make it visible at checkout**: the store's checkout `payment_methods` setting contains `bkash` (default `["cod","bkash","card"]`, filtered by the pack, so a Bangladesh store never shows a card). Cash on
   delivery stays the default choice. Optionally set `statement_descriptor` ("Business name shown to shoppers", up to 22 characters; today it labels Sola's payment page only and is not sent to Stripe) and `attempt_ttl_minutes` ("Payment link stays open for", 5 to 1440, default 30).
5. **Test it**: in `test` mode pay a small order through the bKash sandbox wallet and watch **Payments → Transactions** (status `captured`, fee, net) and the order's **paid** state. Record the run (section 9).

How a bKash payment ends: bKash redirects the shopper to `/public/v1/payments/return/{token}` (the callback URL Sola passed when creating the payment) with an **unsigned** `paymentID` and `status`; Sola treats
that as a hint, **executes** the payment (bKash's two-step flow) and queries it, and marks the attempt paid only when status, amount and currency match. A payment bKash shows as approved but Sola
never executed (attempt expired or cancelled first) is not taken; if money moved after Sola closed the attempt, the row is flagged `late_capture` and appears in module health. Confirm with bKash at onboarding
whether the callback host must be allow-listed (an open onboarding item, ADR-0021 counsel item 3).

To stop: `POST /v1/payments/providers/bkash/disable` (the merchant) or the kill flag (section 8, operators).

### 3.1 Nagad for a Bangladesh merchant (Flow B, first-class since 2026-12-02)

Founders' decision of 2026-12-02: **bKash and Nagad are both first-class Bangladesh providers.** Every Bangladeshi workspace has both **enabled by default** (payments' `providers_enabled` unset →
the country pack's defaults `[bkash, nagad]`; migration `payments/0004` added `nagad` to workspaces whose own list held `bkash`, and `checkout/0004` added `nagad` to their checkout `payment_methods`).
Each is **ready** only once the merchant's own credentials are saved (or in simulator mode). Nothing to switch on in ops.

1. **Merchant** (`payments.manage`): Payments → Providers → Nagad → credentials: `merchant_id`, `merchant_number`, `merchant_private_key` (secret, masked on every read), `pg_public_key`, `mode`
   (`test` = Nagad sandbox). API: `PUT /v1/payments/settings {"credentials": {"nagad": {…}}}`. `credentials.nagad.base_url` is **operator-only** (like bKash's, R11).
2. **Check**: `GET /v1/payments/providers` → nagad `available`, `enabled`, `ready: true`, `refund_mode: "manual"`. The checkout pay-first page then offers **Pay now with Nagad** next to bKash
   (`online:nagad`), and shield's advance page lists both; the shopper chooses and the attempt records the provider.
3. **How a Nagad payment ends**: Nagad sends the shopper back with an **unsigned** `?payment_ref_id=&status=Success|Aborted`; Sola only treats it as a hint and **verifies** the payment with Nagad
   (no execute step) before marking it paid (D-057). Declines and abandoned pages close the attempt (`failed` / `expired`); the shopper can retry with Nagad, bKash or cash on delivery.
4. **Refunds (no Nagad refund API)**: a refund of a Nagad payment (staff in Payments, or shield on a cancelled advance) is recorded as a **pending manual refund** — no money moves in Sola yet. Refund
   the payer from the **Nagad merchant panel**, then confirm it in Sola with Nagad's reference: Payments → the transaction → refund → *Confirm*, i.e. `POST /v1/payments/refunds/{id}/confirm
   {"external_ref": "<Nagad trx id>", "note": "…"}` (permission `payments.refund`). Only then does `payments.payment.refunded` follow (books posts the refund; shield closes the advance).
   If the refund will not be made: `POST /v1/payments/refunds/{id}/cancel {"reason": "…"}`. Watch pending manual refunds in Payments; they also show on the attempt (`refund_mode: manual`).
5. **Stop**: the merchant disables Nagad (`POST /v1/payments/providers/nagad/disable`, bKash stays), or ops flips `payments.provider.nagad.enabled` off (global or per tenant): new Nagad payments
   answer 503 `provider_disabled`; started ones finish.

Nagad's merchant terms, fees, limits and refund rules were **not researched yet** ([`bangladesh-payments-and-bkash.md`](../legal/bangladesh-payments-and-bkash.md) §10): treat every Nagad rule in
Sola as configuration, not a settled fact, and confirm with Nagad at onboarding.

## 4. Connect Stripe for an international merchant (Flow B) and set up the team's Stripe account (Flow A)

**One-time, by ops, on the team's Stripe account (held by Lumetrix)**: ops → Modules → **payments → Settings → global layer**, section `stripe`: `secret_key` (`sk_test_…` or a restricted `rk_test_…`),
`publishable_key`, `connect_webhook_secret` (`whsec_…` of the Connect endpoint below), `api_version` (leave empty to use the pinned `2024-06-20`; if you set it, create the endpoints with the same
version, because event payloads are rendered in the endpoint's version) and `mode` (`test`). The same account's Billing credentials go in **billing → Settings → global**: `stripe.secret_key`,
`stripe.webhook_secret` (the Billing endpoint's secret), `mode`. In Stripe's dashboard (test mode) create:

| Endpoint | URL | Listen to | Secret goes to |
|---|---|---|---|
| Connect (Flow B) | `https://<core>/hooks/payments/stripe` | events on **connected accounts**: `checkout.session.completed`, `.async_payment_succeeded`, `.async_payment_failed`, `.expired`; `payment_intent.succeeded`, `.payment_failed`, `.amount_capturable_updated`, `.canceled`; `charge.refunded`; `charge.dispute.created`, `.closed`; `account.updated`; `payout.paid` | payments `stripe.connect_webhook_secret` |
| Billing (Flow A) | `https://<core>/hooks/billing/stripe` | events on the **account**: `checkout.session.completed`, `customer.subscription.created`, `.updated`, `.deleted`, `invoice.paid`, `invoice.payment_failed` | billing `stripe.webhook_secret` |

Also set the operator-only URLs the module builds links from: payments `return_base_url` (sola-core's public URL) and `connect_return_url` (where merchants land after onboarding; default the console's
`/payments/providers`); billing `public_api_base_url` and `console_billing_url`. `platform_fee_bps` (payments, operator-only, default 0) is Sola's application fee on connected-account charges: a commercial
decision, 0 to 1000.

**Per merchant** (owner or admin, an international workspace, `payments.manage`):

1. console → **Payments → Providers → Stripe → connect**: `POST /v1/payments/providers/stripe/connect` creates (or reuses) a Stripe **Express** connected account on the team's platform account and returns an
   `onboarding_url` (Stripe-hosted; in simulator mode the TEST page). The merchant completes Stripe's onboarding there (business details, bank account: Stripe collects them, Sola never does).
2. Stripe returns the merchant to `connect_return_url`; the console calls `GET /v1/payments/providers/stripe/status`, which **pulls** the account. `account.updated` webhooks and the hourly job
   `payments.refresh_connect` keep it current; ops can run the action `payments.sync_connect_account` for a tenant.
3. The provider is `ready` when the platform keys are present **and** the connected account has `charges_enabled`. Until then `reason` is `platform_not_configured` or `onboarding_incomplete`
   and checkout offers no card (a store with no other method falls back to cash on delivery only where the pack allows it).
4. Enable: the switch **"Take card payments at checkout"**, i.e. `POST /v1/payments/providers/stripe/enable`. Disconnect: `DELETE /v1/payments/providers/stripe/connect` stops Sola using the account (the account remains the merchant's at Stripe) and emits
   `payments.provider.disconnected`.

Charges are **direct charges on the merchant's account** (`Stripe-Account: acct_…`): the merchant is the merchant of record, the Stripe fee is the merchant's, and settlement and payouts are Stripe's.
Countries Stripe does not support for business accounts cannot onboard: they are served by another processor once their country pack offers one (ADR-0021); until then those tenants have no online
provider and cash on delivery or manual methods apply.

## 5. Test versus live

| Gate | What it is | Default |
|---|---|---|
| 1. Integrations mode | `SOLA_INTEGRATIONS_MODE=live` makes the hub build the live adapters at all (production only, ADR-0012, D-026) | `simulator` |
| 2. Credential mode | payments `credentials.bkash.mode` and `stripe.mode`; billing `mode`. Stripe's mode is also read from the key prefix (`sk_test_` / `sk_live_`) | `test` |
| 3. Live flag | `payments.live_mode`, `billing.live_mode` (ops → Flags; global or per tenant) | **off** |
| 4. Adapter gate | the adapter refuses live keys unless the module passes `live_enabled=true`, which it does only when gates 2 and 3 hold | refused |

A `live` credential with the flag off shows reason `live_mode_gated`; the adapter answers 422 `payment_live_gated`. **Do not open gate 3 until** (a) the counsel items in ADR-0021 More Information are closed
for that rail, (b) the sandbox run of section 9 is recorded in the logbook, (c) the team's accounts (bKash merchant account held by patiHash, Stripe account held by Lumetrix) are set up with the right
settlement bank accounts, and (d) the live webhook endpoints exist with live secrets. Go-live order: Stripe platform keys → Connect endpoint → one internal merchant → flag on for that tenant only
(per-tenant flag) → widen. Roll back by turning the flag off (new live payments are refused; existing attempts still finish) and, if needed, the provider's kill flag (section 8).

## 6. Webhook endpoints, secrets and rotation

| Endpoint | Provider | Authenticity | Secret / key | Notes |
|---|---|---|---|---|
| `POST /hooks/payments/stripe` | Stripe Connect events of the team's platform account | `Stripe-Signature` (HMAC-SHA256 over `t.body`, 5-minute tolerance) verified **before** parsing; the tenant comes from the event's connected `account` only, never from metadata | payments `stripe.connect_webhook_secret` | 404 in simulator mode |
| `POST /hooks/billing/stripe` | Stripe Billing events of the platform account | same | billing `stripe.webhook_secret` | 404 in simulator mode |
| `POST` or `GET /hooks/payments/bkash`, `/hooks/billing/bkash?t=<return token>`, `/hooks/billing/nagad?t=<return token>` (Nagad, 2026-12-02) | bKash / Nagad callbacks and notifications | **none** (bKash does not sign): the body is a hint, the payment is pulled and matched | — | routed by `paymentID` through a `SECURITY DEFINER` function |
| `POST /hooks/payments/simulator`, `/hooks/billing/simulator` | the simulator | `X-Sola-Signature` HMAC | key derived from `SOLA_LINK_SECRET` | 404 outside simulator mode |

Every delivery is persisted under the provider's event id (`payments.webhook_events`, `billing.webhook_events`: a digest, never the body) and acknowledged 200 once persisted; duplicates are
acknowledged and dropped; a provider outage while pulling leaves the event `failed` with a retry job and still answers 200. A redelivery of an event whose processing failed is processed again.
Forged, tampered, expired and unsigned Stripe bodies answer 401 and change nothing.

**Rotate a Stripe webhook secret** (Stripe's "roll secret" keeps the old one valid for a window): (1) in Stripe roll the endpoint secret with an expiry, (2) set the setting to **`whsec_new,whsec_old`** (comma separated;
every value is tried), (3) watch `payments_webhooks_total{result="rejected"}` (or `billing_webhooks_total{outcome="rejected"}`) stay at zero for a day, (4) remove `whsec_old`.
**Rotate the Stripe API key**: create a restricted or new secret key, write it to `stripe.secret_key` (global layer; masked afterwards), run a test payment, expire the old key in Stripe; no state depends on the key.
**Rotate bKash credentials**: the merchant (or ops for Sola's billing account) writes the new values; new calls use them at once.
**`SOLA_LINK_SECRET`** signs every public link (checkout links, payment return links, billing pay and return links, simulator sessions): changing it **invalidates all outstanding links** (a shopper on a provider
page returns to a dead link; the reconcile job still pulls the attempt, so no money is lost, but the order page will not redirect). There is no overlap window: rotate it as a planned change, off-peak.
Secrets never appear in logs, audit rows or any `/ops/v1` response (presence only, masked).

## 7. Day-to-day operations

**A shopper paid but the order is still waiting.** (1) Console → Payments → Transactions → the attempt: status and its **webhook trail**. (2) **Sync**: `POST /v1/payments/attempts/{id}/sync` (pulls the provider now).
(3) Ops: action `payments.reconcile_provider {provider, since}` for the tenant (pulls every open or recently paid attempt since `since`, default 7 days, and retries pending refunds with their original idempotency keys).
(4) A Stripe event that never arrived: check the Connect endpoint's secret and `payments_webhooks_total{result="rejected"}`; replay with `payments.replay_webhook {event_id}` (re-pulls the object; raw bodies are not stored).
Jobs also do this on their own: `payments.expire_attempts` every minute, `payments.reconcile_pending` every five minutes (open attempts not synced for two minutes), `payments.sync_settlements` every six hours,
`payments.refresh_connect` hourly, `payments.process_webhook` for events whose pull failed (ten tries).

**An attempt shows `late_capture`.** Money moved after Sola had closed the attempt (cancel or expiry race). The money is recorded, not dropped. Decide with the merchant: keep it against the order or refund it.
**bKash shows paid but Sola expired it:** by design an approved but unexecuted bKash payment is not taken; ask the shopper to retry, or reconcile with the merchant's bKash statement.

**Refunds** (permission `payments.refund`, owner and admin): console → the transaction → **Refund**, or `POST /v1/payments/attempts/{id}/refund {"amount": {"minor": 50000, "currency": "BDT"}, "reason": "…"}`
(omit `amount` for everything still refundable). 201 = succeeded, 202 = pending at the provider; 409 `refund_in_progress` (one pending refund per attempt), 422 `refund_exceeds_captured`,
`payment_not_refundable`; 503 `refunds_disabled` when the flag `payments.refunds` is off. Refund amounts are bounded by captured minus refunded minus lost disputes. A **return** of an order paid online is refunded by
sales automatically (job `sales.refund_online_payment`). Books: an open credit note is paid first, otherwise the customer advance is reversed. A refund made in the provider's own dashboard is picked up by the webhook or the
reconcile job and appears as a refund with origin `provider`. Refunding returns money the merchant's account holds; Sola moves nothing.

**Disputes (chargebacks), Stripe only.** `charge.dispute.created` → attempt `disputed`, row in Payments → Disputes, event `payments.dispute.opened`, books moves the amount to **1157 Payments held in disputes**.
Evidence is submitted **in the merchant's Stripe dashboard** (Sola does not host evidence submission yet). `charge.dispute.closed`: won → money back to clearing; lost → recorded as `dispute_lost` (never a refund) and
books pays the capture back from the hold; sales records the loss on the order. Chargeback liability between Sola, the merchant and Stripe is a counsel item (ADR-0021 item 6).

**Settlements and fees.** `payments.settlement.recorded` is published when a Stripe payout is **paid** (pending and in-transit payouts are recorded and published once paid; failed or cancelled ones never):
books posts Dr bank (net) + Dr gateway fees `6310` / Cr clearing `1156`. bKash has **no payout API**: its fees stay with the merchant's bank and wallet reconciliation (books → bank statement import).
`payments.sync_settlements {since}` pulls payouts on demand. Clearing accounts should net to zero after a payout; a non-zero balance is the first thing to inspect when the ledger and the provider disagree.

**A merchant cannot take payments.** `GET /v1/payments/providers` and ops → tenant → Payment providers show the first failing `reason` (section 11).

### 7.1 Advance fees (shield on payments, since 2026-12-02)

shield's advance delivery fee on risky cash-on-delivery orders is collected **through this module** (ADR-0021 step 4; [`shield.md`](../architecture/modules/shield.md) §3.1): a payments attempt with
purpose `advance_fee`, ref `sales.order <order>`, on the provider the shopper chooses (Bangladesh: the merchant's own bKash or Nagad merchant account, bKash the default). The legal frame is the Digital Commerce Operation
Guidelines 2021 as researched in [`kb/legal/bangladesh-payments-and-bkash.md`](../legal/bangladesh-payments-and-bkash.md) §5 — **research, not reviewed by counsel**; every number below is an
operator-editable setting with its source (`GET /v1/shield/compliance` shows the rules, sources and warnings for a workspace).

* **Prerequisite.** bKash or Nagad must be enabled and ready for the merchant (sections 3 and 3.1). Without a usable provider shield sends the order to **manual review** with "cannot be collected online: set up bKash under
  Payments → Providers" instead of sending a dead link. Fix the provider, then the merchant re-requests the advance (override `advance_fee`) or approves.
* **Flow.** shield sends the link; the shopper opens it and picks the provider; `POST /public/v1/shield/advance/{token}/pay` opens a payments attempt and redirects to bKash or Nagad (or the TEST page). A declined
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
  * *Refund overdue*: `shield.advance_fee.refund_overdue` at `refund_due_at` while money is still held. Refund by hand now; when Sola cannot refund (below), refund off-platform and record it.
  * `refund_window_closed`: bKash refunds a payment only within **60 days** (`advance_refund_window_days`). Refund from the merchant's bKash account by other means (e.g. send money to the payer's
    wallet from the merchant account, per the merchant's bKash agreement) and record it in books (`POST /v1/books/payments`, outbound, reason "advance refund").
  * `refund_failed`: typically the merchant's bKash **collection balance is too low** (bKash pays refunds from it, error 2023); top up and retry.
  * `refund_outside_sola`: Nagad has no refund API; refund from the Nagad merchant panel and record it.
  * A **refused** delivery's advance is never refunded automatically: whether the merchant may keep it is open with counsel (Q8d); books keeps it as a liability (`advance_on_refusal = refund`) until
    the merchant decides.
* **Disclosures.** For a Bangladeshi workspace the advance page shows a Bangla-first block before the pay buttons (seller and identity number, what the advance covers, delivery time, refund policy and
  deadline, refusal policy (needs counsel), consent, complaint channel). Merchants fill `merchant_name`, `merchant_identity_type` / `merchant_identity_number` and `complaint_contact` in shield settings;
  `GET /v1/shield/compliance` warns while they are empty.
* **In-flight wallet advances (deprecated).** Advances requested before 2026-12-02 finish on shield's old wallet path (callbacks `/hooks/shield/{bkash,nagad}/…`, wallet refunds). ops → Modules →
  shield health → `legacy_wallet_advances` counts them. Run the global action **`shield.migrate_advance_payments`** with `dry_run: true` (the default) to list them per workspace, then
  `dry_run: false` to move the open ones onto payments on the same link (each is verified with the wallet one last time first; a wallet payment completed later is kept and owed back). Paid ones
  remain refundable through the wallet. The migration is idempotent; rerun until `remaining.open` is 0.
* **Nagad (first-class since the founders' decision of 2026-12-02).** See section 3.1: enabled by default for Bangladeshi workspaces; the advance page offers bKash and Nagad, the shopper chooses.
  A Nagad advance refund (cancellation) becomes a **pending manual refund**: refund the payer in the Nagad merchant panel, then confirm it in Sola (section 3.1).

## 8. Kill flags and kill switches

| Tool | Stops | Keeps working | Use for |
|---|---|---|---|
| **Provider kill flag** `payments.provider.bkash.enabled` / `payments.provider.nagad.enabled` / `payments.provider.stripe.enabled` (ops → payments → Flags, global or per tenant; set `false`; all default on) | **new** payments: `CreatePayment` answers **503 `provider_disabled`** (reason `provider_killed`); checkout falls back to the other choices | verified webhooks, pulls and refunds: payments already started finish (the client builder does not check enablement, and the Stripe and bKash hooks are not stopped by it) | a provider outage or incident; one merchant's broken credentials; a suspected fraud pattern |
| `billing.provider.bkash.enabled` / `billing.provider.nagad.enabled` (default on; global or per tenant) | **new** payments of Sola's own invoices by that wallet (503 `provider_disabled`; the other wallet is still offered) | payments already opened, callbacks, pulls | a wallet outage or incident on the team's account |
| `payments.refunds` flag off | refunds (503 `refunds_disabled`; shield's automatic advance refunds retry, then the overdue alert fires) | captures, webhooks | a refund bug |
| `payments.live_mode`, `billing.live_mode` off | live credentials (section 5) | test and simulator | roll back a go-live |
| `billing.suspend_on_nonpayment` off | suspensions: dunning stops at `grace` | reminders, invoices, payments | a billing mistake that would suspend good tenants |
| **Module kill switch** `payments` or `billing` ([`kill-switch.md`](kill-switch.md)) | routes (503 `module_killed`), jobs and consumers of that module; port mutations; the **hooks answer 503** so providers retry after release | reads of other modules | corrupted postings or a runaway loop. Unlike the generic webhook rule in the kill-switch runbook, these two modules answer 503 on their hooks (providers retry for days); nothing is lost because Stripe retries and bKash callbacks are re-pulled by the reconcile job after release |

Procedure for a provider kill: flip the flag (global or the tenant), verify with a `GET /v1/payments/providers` (`killed: true`) and a failing `CreatePayment` (503), open an incident ([`incident-response.md`](incident-response.md))
if shoppers are affected, release by setting the flag back (clear the override or `true`). An **auto-drafted incident on a provider error rate is not built**: watch `payments_provider_errors_total{provider,op}`.

## 9. Sandbox run (the live gate)

ADR-0021 requires a recorded sandbox run per adapter before any live traffic. Run these in a **staging** stack with real test credentials (never in the dev stack's simulator mode) and write the result in
the logbook (the first run creates `kb/logbook/sandbox-runs.md`: date, who, stack version, credential mode, each step's outcome, request ids). Do not paste secrets.

| # | bKash sandbox (merchant-owned credentials) | Stripe test mode (platform + connected test account) |
|---|---|---|
| 1 | Create payment → redirect → approve with a sandbox wallet → return → **execute** → attempt `captured`, amount and currency match, fee shown | Connect onboarding of a test account to `charges_enabled`; `account.updated` received |
| 2 | Decline and cancel paths: attempt `failed` / `cancelled`, stock hold released at checkout | Checkout with test card `4242…` → webhook verified → pull → `captured`; 3-D Secure test card → `requires_action` then captured |
| 3 | Forged callback (wrong `paymentID`, wrong amount): nothing changes | Forged and replayed webhooks: 401 / duplicate, no state change; secret rotation with two secrets |
| 4 | Refund full and partial; refund over the captured amount refused | Refund full and partial; refund in the Stripe dashboard appears as origin `provider` |
| 5 | Idempotent retry of the create call after a timeout does not double-charge | Dispute simulation (Stripe test dispute card): `disputed`, books holds, close won and lost |
| 6 | — (no payout API: confirm fees against the wallet statement) | Payout recorded with fees; books clearing nets to zero |
| 7 | Flow A: invoice pay link end to end on the team's test account | Flow A: subscription checkout, trial, renewal, failed renewal → dunning, cancel |

Each failure becomes a bug in `kb/logbook/bugs.md`. Only after a clean run and the counsel items may gate 3 of section 5 be opened.

## 10. Billing: dunning, suspension, reactivation, manual reconciliation (Flow A)

**Lifecycle in brief** ([`billing.md`](../architecture/modules/billing.md) §3, flow in [`overview.md`](../architecture/overview.md) §6.6): a new workspace starts a trial (`trial_plan` growth, 14 days) →
the owner buys a plan (BD: a BDT invoice with a bKash pay link; elsewhere: Stripe Checkout) → renewals (BD: a new invoice each cycle; Stripe charges the card). An unpaid invoice is **due** on day 0, the
subscription becomes **past due** on day 1, reminders go to the owners on days 0, 3 and 7 (`dunning_schedule_days`), the last reminder starts **grace** (`grace_days`, default 7) and at day 14
the workspace is **suspended** (`platform.tenants.status = suspended`, the existing `tenant_suspended` path) unless `billing.suspend_on_nonpayment` is off. **A payment ends dunning at any stage**,
lifts a billing suspension at once and restarts a period that already ran out. A suspension an operator made for another reason is never lifted by billing. The sweep runs hourly; a late sweep takes every overdue step.

A suspended workspace cannot sign in and every `/v1` route answers 403 `tenant_suspended`, **but the public pay link in the notices still works** (it is how a suspended merchant pays; a pay link stays valid
for 120 days after the invoice's due date). Tell the merchant to use the link in the last reminder. There is no console for a suspended workspace yet (billing.md §12).

| Situation | Do this |
|---|---|
| See a tenant's state | ops → Tenants → the tenant → **Billing** panel (`GET /ops/v1/tenants/{tid}/billing`): plan, status, rail, collection, issuer, past-due date, entitlements, good standing. Overview shows counts per status and **MRR per currency** |
| A merchant paid (bKash or Nagad) but billing did not notice | have the merchant open the invoice's pay link again with the same wallet (`?provider=bkash` or `nagad`: the open attempt is pulled, a bKash one executed); if the money arrived outside the rail, use **manual reconciliation** below |
| A merchant paid twice (started on Nagad, paid by bKash, then finished the Nagad page) | the second capture is recorded, never dropped: `payment_unapplied` notice to the owner, audit `billing.payment.unapplied` with the account. Refund it from that wallet's merchant panel and record it, or credit it |
| A merchant paid by card but billing did not notice (lost webhook) | action `billing.sync_from_stripe` for the tenant (pulls and mirrors the Stripe subscription) |
| Manual invoice reconciliation (bank transfer, cash, bKash or Nagad outside the pay link) | action **`billing.mark_invoice_paid {invoice_id, reference, account?}`** (dangerous: `confirm: true` and a reason). It applies the payment exactly like a provider payment (`payment_ref = manual:<reference>`), ends dunning and lifts a billing suspension. Keep the bank, bKash or Nagad transaction id in `reference`, and set `account` (`bkash` or `nagad`) to the patiHash account the money reached so revenue counts it there; it is audited |
| Forgive an invoice | **`billing.void_invoice {invoice_id, reason}`** (dangerous). Voiding the unpaid renewal ends dunning and lifts a billing suspension. A voided invoice keeps its number (numbers are gapless per rail and year) |
| Give a merchant time | **`billing.reactivate_tenant {days?, reason?}`**: lifts a billing suspension without payment, status `grace` until now + `days` (default `grace_days`); after that dunning suspends again. Or **`billing.extend_trial {days}`** for a Sola trial |
| Comp or migrate a plan | **`billing.set_plan {plan_code, reason?}`**: starts the plan now without payment (409 while an invoice is unpaid or for a Stripe-managed subscription: change it in Stripe, then sync) |
| Rehearse dunning | **`billing.run_dunning {as_of?, tenant_id?}`** (global): runs the sweep now and returns a report; `tenant_id` limits it to one workspace — always pass it with `as_of` on a shared stack, or every workspace is renewed, dunned and suspended as of that time; `as_of` (a future time) is refused in production |
| Stop suspensions platform-wide | flag `billing.suspend_on_nonpayment` off (dunning stops at grace); turn back on after the fix |
| Plans are advisory or enforced | flag `billing.enforce_entitlements` (default off): on, every plan change makes the plan's modules the workspace's enabled modules (identity, ops and billing are never disabled) |
| Change prices, trial length, dunning days, grace, issuer text | billing settings (global layer) `plans`, `trial_days_default`, `dunning_schedule_days`, `grace_days`, `issuer_bd`, `issuer_intl`. A broken catalog answers 503 `billing_settings_invalid` and degrades health instead of charging a wrong price. International prices are placeholders until set |

Invoice numbers are `SOLA-BD-<year>-<6 digits>` and `SOLA-INT-<year>-<6 digits>`, gapless per rail; the BD sequence restarts each **fiscal year** (July–June, Mushak-6.3; the year in the
number is the fiscal year's start), the international one each calendar year (`issuer_*.fiscal_year_start_month`). Credit notes have their own sequences (`SOLA-BD-CN-…`, `SOLA-INT-CN-…`).

### 10.1 Tax on Sola's own invoices (billing 0.2, country-locked)

Procedures for changing a rate, adding a country, filing-support exports and the go-live checklist are in [`tax.md`](tax.md); this section is the billing-side summary.

**Not tax advice.** Rates and rules come from the research in [`kb/legal/tax-per-market.md`](../legal/tax-per-market.md) and are **unverified by an adviser** until
`tax.rules.<country>.verified_by_adviser` is set with the adviser's name recorded in the research's *Counsel status*. Every invoice snapshot and the health details
(`tax_setup_warnings`) say so.

* **Who taxes what.** The regime is the **issuing entity's** country: patiHash (`issuer_bd`, always BD) → **BD VAT** on the bKash rail; Lumetrix (`issuer_intl`, AU) → **AU GST** on the
  Stripe rail. The workspace's country chooses the rule: domestic (BD → BD: `VAT15`; AU → AU: `GST10`) or foreign (AU → elsewhere: `GST_EXPORT` 0 % only with a declared **business**
  customer and **no Australian establishment**, otherwise `GST10` until an operator reviews). A BD workspace is never billed by Lumetrix and vice versa: such an invoice is refused
  with 422 `billing_country_locked` (only possible after a country migration).
* **Rates are not billing's.** The rate of each code (and its effective date, rounding, invoice rules) comes from the platform tax engine (`internal/platform/taxpack`, operator overrides in
  books' global setting `tax_rate_overrides`). Billing chooses only *which code* applies: settings `tax.rules.BD.domestic_code` (`VAT15` | `VAT5` | `VATEX`, C-BD-6) and
  `tax.rules.AU.{domestic_code, foreign_code, foreign_fallback_code}`. The schema offers only that country's codes: putting `GST10` under BD is refused at write time.
* **Prices declared net or gross** per currency: `tax.price_basis` (defaults `BDT: inclusive` — the Tk price is the total and VAT is carved out; `AUD: inclusive`; `USD: exclusive`).
  Changing it affects invoices issued afterwards only.
* **The issuer's registration**: set `issuer_bd.registration_id` (patiHash's **BIN**) and `issuer_intl.registration_id` (Lumetrix's **ABN**). Until then invoices print a warning. If an
  entity is **not registered** for VAT / GST, turn `issuer_*.tax_registered` off: its invoices then carry no tax and are plain "Invoice" documents (an unregistered business must not charge
  GST or issue Mushak-6.3).
* **What an invoice carries**: `net_minor + tax_minor = amount_minor`, per-line code / rate / tax, and a frozen `tax` snapshot (regime and version, code, rate, inclusive, title "Tax Invoice"
  + Mushak-6.3 for BD / "Tax invoice" for AU, issuer and buyer with their BIN / ABN, the regime's required fields, source URL, `verified_by_adviser`, warnings). A rate change never
  rewrites an issued invoice. **Invoices issued before 0.2 are `tax_status: legacy`** (tax 0) and are not changed.
* **Buyer details** (workspace → Billing → Tax details, `PUT /v1/billing/tax-profile`): legal name, address, BIN / ABN / tax id, business or consumer, VAT withholding entity (BD),
  Australian establishment (outside AU). A plan purchase is refused with 422 `tax_profile_required` (and the missing fields) when the tax invoice must show the buyer (BD above Tk 25,000;
  AU at A$1,000 or more; an export to a business needs its tax id). A **consumer outside Australia** is refused with 422 `tax_review_required`; after checking (with the adviser if in doubt)
  run **`billing.review_tax_profile {note}`** for the tenant (audited; `clear: true` removes it).
* **Stripe rail**: billing creates one Stripe **tax rate** per (regime, code, rate, inclusive) on the team's account (`POST /v1/tax_rates`, metadata `sola_tax_key`), stores the id in
  `billing.provider_tax_rates` and attaches it to the subscription Checkout Session line; Stripe then charges it on every renewal and billing **mirrors the tax from the verified
  `invoice.paid` / `invoice.payment_failed` events** (`tax_status: provider`; a difference from the expected tax is a warning on the invoice). **Existing Stripe subscriptions keep the
  tax rate they were created with**: after a rate change or a price-basis change, have the merchant re-subscribe (plan change) or update the subscription's tax rate in the Stripe dashboard.
* **VAT withheld at source (BD VDS)**: a workspace that declares itself a withholding entity (any limited company, turnover ≥ Tk 10 crore) is invoiced in full but pays
  **`amount_due_minor` = total − VAT** by bKash; the VAT part is `vds_status: pending` until the Mushak-6.6 certificate is recorded — by the owner (`POST /v1/billing/invoices/{id}/vds-certificate`)
  or by ops (**`billing.record_vds_certificate {invoice_id, certificate_number, certificate_date}`**). It is **never dunned**. The tax summary lists `certificates_pending` per month: chase them
  before filing (s.50: the adjustment needs the certificate, within 6 tax periods).
* **Refunds = credit notes**: refund on the provider (bKash merchant portal / Stripe dashboard) first, then record it with **`billing.record_refund {invoice_id, amount_minor, reference, reason,
  off_platform?}`** (dangerous). It issues a numbered credit note (BD: Mushak-6.7 fields: original invoice number and date, nature, VAT effect pro rata; the recipient's BIN is flagged when the
  VAT effect exceeds Tk 5,000). bKash refunds are refused after `bkash.refund_window_days` (60) or beyond `bkash.max_partial_refunds` (10) unless `off_platform: true` (a bank transfer).
  Invoices paid net of VAT withheld at source are refused (`vds_refund_manual`): refund with the adviser off the system. A refund never deducts fees from the customer.

### 10.2 Revenue by settlement account and holder entity (Sola's own revenue)

`GET /ops/v1/billing/revenue?from=YYYY-MM-DD&to=YYYY-MM-DD[&reporting_currency=USD&holder=patihash|lumetrix&account=bkash|nagad|stripe&currency=BDT][&format=csv]` (permission
`ops.billing.read`; read-only operators have it). Two levels that always add up (founders, 2026-12-02):

| Settlement account | Holder entity |
|---|---|
| bKash merchant account (`bkash`) | **patiHash** (`patihash`, Bangladesh) |
| Nagad merchant account (`nagad`) | **patiHash** |
| Stripe account (`stripe`) | **Lumetrix** (`lumetrix`, Australia) |

* **Per account and per holder** × currency (× plan × month in the holder's time zone): invoiced (issue date), collected (payment date: the cash that reached the account), VAT withheld at
  source, tax collected, refunded (credit-note date; a refund leaves the account that collected the invoice), outstanding (at the period end) and **net revenue excluding VAT / GST**.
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
* **Tax summary for filing support**: `GET /ops/v1/billing/tax-summary?from&to[&holder&country][&format=csv]` — per holder entity (bKash and Nagad together under patiHash), regime, code, currency and month: taxable value and output tax of
  invoices issued, tax on invoices paid, VAT withheld, certificates pending, credit notes and net tax. It is **not a return**: the adviser files Mushak-9.1 (monthly, 15 days after the month —
  restored 14 Oct 2026) and the BAS.
* **Income-tax note (R23)**: the ITES income-tax exemption is reported to require income received by **bank transfer**: sweep the bKash **and Nagad** collection balances to patiHash's bank account promptly
  and keep the transfer records (counsel Q12). Keep Bangladeshi financial records **12 years** (R16): billing never deletes invoices or credit notes.

### 10.3 bKash collection rules for Sola's subscription (research, not legal advice)

From [`kb/legal/bangladesh-payments-and-bkash.md`](../legal/bangladesh-payments-and-bkash.md) §3: collection is a **pay link per cycle** (`bkash.collection_mode = pay_link_per_cycle`):
the merchant authorises **every** payment with wallet number, OTP and PIN on bKash's page; nothing is debited automatically and Sola makes no charge attempts of its own. The console shows this
(`collection_notice`, English and Bangla). bKash's auto-debit products (Subscription Payment, Direct Charge) need enablement on the team's account, fixed amounts and counsel first (Q2, Q6).
An optional cap `bkash.max_payment_minor` refuses larger pay links (422 `payment_amount_over_limit`); otherwise bKash's own limit errors are shown as returned.

### 10.4 Nagad for Sola's subscription (patiHash's Nagad merchant account, 2026-12-02)

Bangladeshi merchants pay each Sola invoice by **bKash or Nagad**, their choice on the billing page (one pay button per usable wallet; `pay_providers` in the subscription) or on the pay link
(`?provider=nagad`). Both settle to **patiHash**; the invoice, its number, the issuer "patiHash · SOLA team" and the BD VAT rules are the same whichever wallet pays.

* **Set up**: billing → Settings → global → `credentials.nagad` (`merchant_id`, `merchant_number`, `merchant_private_key`, `pg_public_key`; masked; `base_url` operator-only) for patiHash's Nagad
  merchant account; `mode` follows billing's `mode` and `billing.live_mode`. Until complete, Nagad shows `ready: false` (`credentials_missing`) outside simulator mode and is not offered; health
  shows `nagad_configured` and `bd_pay_providers`, and is degraded only when **neither** wallet is configured.
* **Callback**: Nagad returns the payer to the billing return link (or `/hooks/billing/nagad?t=…`) with an unsigned `payment_ref_id`; billing pulls the payment from Nagad before applying it.
* **Kill**: flag `billing.provider.nagad.enabled` off (global or per tenant): Nagad is no longer offered; bKash still is. Both off → 503 `payment_provider_unavailable` (no invoice is issued for
  a purchase).
* **Refunds**: made in the Nagad merchant panel, recorded with `billing.record_refund` (a credit note; the credit note's `account` is `nagad`). No refund window is enforced until an operator sets
  `nagad.refund_window_days` from Nagad's confirmed rules (`nagad.source_note`, `verified_by_adviser` stays false until counsel signs off).
* **Not researched**: Nagad's merchant terms, fees, limits, settlement timing and refund rules for patiHash's account — ask Nagad and counsel before going live (founders' questions in the report).

## 11. Health, metrics and troubleshooting

**Health**: ops → Modules → payments / billing (`GET /ops/v1/modules`). `payments` is **degraded** when an attempt is overdue more than 15 minutes or a webhook is `failed`; details show `integrations_mode`,
`platform_stripe_configured`, `platform_stripe_mode`, `live_mode_allowed`, `providers_killed` and counts (`open_attempts`, `overdue_attempts`, `pending_refunds`, `failed_webhooks`, `open_disputes`).
`billing` details show valid settings, provider configuration (degraded in live integration mode without credentials), subscription counts per status, MRR per currency and the last sweep report.

**Metrics** (Prometheus, `/metrics`): `payments_attempts_created_total{provider,purpose}`, `payments_attempts_finished_total{provider,status}`, `payments_webhooks_total{provider,result}`,
`payments_refunds_total{provider,status}`, `payments_provider_errors_total{provider,op}`, `payments_amount_mismatch_total{provider}` (**alert on any increase**), `payments_late_captures_total{provider}`;
`billing_invoices_issued_total{rail,kind}`, `billing_invoices_paid_total{rail}`, `billing_payments_failed_total{rail}`, `billing_webhooks_total{provider,outcome}`,
`billing_subscription_transitions_total{to}`, gauges `billing_subscriptions{status}` and `billing_mrr_minor{currency}`. No dashboard or alert rule ships yet.

**Why a provider cannot take a payment** (`reason` in `GET /v1/payments/providers`, shown in ops per tenant; the first failing, in this order):

| `reason` | Meaning | Fix |
|---|---|---|
| `not_in_country_pack` | the workspace's pack does not offer this provider (stripe in Bangladesh, bkash elsewhere) | by design; only a different country pack changes it |
| `provider_killed` | the kill flag is off (global or this tenant) | section 8 |
| `disabled_for_tenant` | not in the merchant's `providers_enabled` | merchant enables it (section 3 or 4) |
| `credentials_missing` | bKash credentials incomplete | merchant saves the four values |
| `platform_not_configured` | the team's Stripe platform keys are absent (global settings) | ops, section 4 |
| `onboarding_incomplete` | the connected account cannot take charges yet | merchant finishes Stripe onboarding; `payments.sync_connect_account` |
| `disconnected` | the merchant disconnected Stripe | reconnect |
| `live_mode_gated` | live credentials with the live flag off | section 5 (do not rush it) |

**Error codes you will see**: 503 `provider_disabled`; 422 `provider_unavailable`, `provider_not_ready` (with `reason`), `amount_mismatch` (client amount differs from the order's due; never trusted),
`nothing_due`, `idempotency_key_reused`, `refund_exceeds_captured`, `payment_not_refundable`, `payment_live_gated`; 409 `refund_in_progress`, `already_paid`; 400 `card_data_rejected` (a card-like number in a path or query).

| Symptom | Likely cause | Check |
|---|---|---|
| Webhooks rejected (`result="rejected"`) | wrong `stripe.connect_webhook_secret`, API-version mismatch, or a proxy changing the body | the secret in ops (masked, last four), the endpoint's version in Stripe, `payments.webhook_events` |
| Attempts pile up `requires_action` | shoppers abandon, or returns are not arriving (wrong `return_base_url`) | `return_base_url` is sola-core's public URL; the expire job closes them after `attempt_ttl_minutes` |
| `payments_amount_mismatch_total` increases | a provider record differs from the attempt (currency or amount): the payment is **not applied** | the attempt detail; contact the provider; never mark it paid by hand |
| Invoice paid at the provider but `open` in billing | lost webhook, or the amount differed (a `payment_failed` record with `amount_mismatch`), or the invoice was voided meanwhile (money recorded on the voided invoice with a `payment_unapplied` notice) | invoice detail, `billing.sync_from_stripe`, then `billing.mark_invoice_paid` with the reference |
| A tenant was suspended by mistake | a billing suspension for an unpaid invoice that was actually paid outside the rail | `billing.mark_invoice_paid`, or `billing.reactivate_tenant`; then fix the cause |
| A plan purchase answers 422 `tax_profile_required` / `tax_review_required` | the tax invoice needs the buyer's details, or a consumer abroad is held | the merchant adds Tax details; for a consumer, `billing.review_tax_profile` (section 10.1) |
| An invoice's tax snapshot warns "provider charged …" | the Stripe subscription carries an old tax rate (rate or price-basis change) | update the subscription's tax rate in Stripe or re-subscribe; the mirrored amounts are what Stripe charged |
| The revenue total says `complete: false` | no FX rate on or before the end date for a currency | `billing.set_fx_rate` for that currency, reload |
| 503 `tax_unavailable` on checkout or renewal | the tax engine's operator overrides are invalid (books setting `tax_rate_overrides`) | fix the override in ops (books → settings); no invoice is issued without tax data |

## 12. Limitations

* **Nothing live**: no sandbox run, no live credentials, four gates closed; the counsel items of ADR-0021 are open (tax per rail, revenue attribution across the two accounts, bKash subscription and platform terms, licensing,
  PCI confirmation, chargeback liability). Do not tell a merchant that cards or bKash payments work in production.
* bKash: no authorise / capture, no void, no payout API, no recurring (a pay link per cycle); Bangladeshi shoppers cannot pay by card (deliberate).
* Stripe plan changes open a replacement checkout (no `UpdateSubscription` in the port yet); resuming a cancellation goes through the customer portal.
* Disputes evidence is handled in the Stripe dashboard; there is no auto-drafted incident on provider error rate; `payments.webhook_events` has no retention job; a seeded demo attempt is unknown to the in-memory
  simulator (refunding it fails at the provider) — see [`payments.md`](../architecture/modules/payments.md) §12 and [`billing.md`](../architecture/modules/billing.md) §12.
* shield's advance delivery fee runs on payments since 2026-12-02 (section 7.1); only advances requested before then still finish on the deprecated `wallet` kind until
  `shield.migrate_advance_payments` moves them. The payments bKash adapter targets v1.2.0-beta (no Auth & Capture, which v2 offers; legal research R20).
* Tax and revenue limitations (only Bangladesh and Australia have regimes, stored books codes are not migrated on a rate change, nothing adviser-verified, the threshold monitor and return exports are not built): [`tax.md`](tax.md) §12.
* Billing tax: no Mushak-6.3 PDF rendering yet (the invoice API carries every field); credit notes are recorded, not executed on the provider; Stripe refunds are not mirrored automatically;
  existing Stripe subscriptions are not migrated when a rate changes; the customer country's own VAT / GST is never computed (reverse charge is the customer's) — see
  [`billing.md`](../architecture/modules/billing.md) §12.
