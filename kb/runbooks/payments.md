# Runbook — Payments and billing (bKash, Stripe, subscriptions)

> Status: **Living** · Owner: Ops with the `payments` and `billing` module teams · Created 2026-12-02 · Design:
> [ADR-0021](../adr/0021-payment-providers.md) (accepted 2026-12-01), [ADR-0019](../adr/0019-country-packs.md), [ADR-0012](../adr/0012-integration-ports-and-simulators.md),
> D-057 (pull-to-verify), D-064 (kill switches) · Modules: [`payments`](../architecture/modules/payments.md) (Flow B),
> [`billing`](../architecture/modules/billing.md) (Flow A) · Flows: [`overview.md`](../architecture/overview.md) §6.5, §6.6, §10.7
>
> **Read first: nothing here moves real money today.** Everything runs in simulator mode, or against test-mode / sandbox credentials once someone supplies them.
> No run against bKash's sandbox or Stripe's test mode is recorded in the logbook, and every live rail is blocked on the ADR-0021 counsel items. Sections 3, 4 and 9
> are the procedures for the day those gates open; they are written so that the sandbox run itself (section 9) produces the evidence the gate asks for.

Contents: 1 The model in one page · 2 Simulator and the TEST page · 3 Enable bKash for a Bangladesh merchant · 4 Connect Stripe for an international merchant ·
5 Test versus live · 6 Webhook endpoints, secrets and rotation · 7 Day-to-day operations (reconciliation, refunds, disputes, settlements) ·
8 Kill flags and kill switches · 9 Sandbox run (the live gate) · 10 Billing: dunning, suspension, reactivation, manual reconciliation ·
11 Health, metrics and troubleshooting · 12 Limitations

---

## 1. The model in one page

| | Flow B — a shopper pays the merchant | Flow A — a merchant pays Sola |
|---|---|---|
| Module | `payments` (core tier, tenant-scoped) | `billing` (platform tier, always on) |
| Money goes to | the **merchant's own** account: its bKash merchant account (Bangladesh) or its Stripe Connect connected account (elsewhere). Sola never holds it | the **team's** accounts: the bKash merchant account (held by patiHash) or the Stripe account (held by Lumetrix). Sola presents as one SOLA team; the entity names appear only as legal issuer on invoices |
| Credentials | the merchant's (bKash app key, secret, user, password: tenant settings, masked) or Stripe Connect (the merchant's `acct_…` plus the team's platform key, global settings) | the team's platform credentials (global settings only, ops-managed, masked) |
| Rail chosen by | the tenant's **country pack**: `BD` → bKash (cash on delivery stays the default, no cards for Bangladeshi shoppers); every other country → Stripe | the pack's billing rail: `BD` → bKash invoice and pay link per cycle in BDT (`sola_managed`); other countries → Stripe Billing in USD or AUD (`provider_managed`) |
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
| `POST` or `GET /hooks/payments/bkash`, `/hooks/billing/bkash?t=<return token>` | bKash callbacks and notifications | **none** (bKash does not sign): the body is a hint, the payment is pulled and matched | — | routed by `paymentID` through a `SECURITY DEFINER` function |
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

## 8. Kill flags and kill switches

| Tool | Stops | Keeps working | Use for |
|---|---|---|---|
| **Provider kill flag** `payments.provider.bkash.enabled` / `payments.provider.stripe.enabled` (ops → payments → Flags, global or per tenant; set `false`) | **new** payments: `CreatePayment` answers **503 `provider_disabled`** (reason `provider_killed`); checkout falls back to the other choices | verified webhooks, pulls and refunds: payments already started finish (the client builder does not check enablement, and the Stripe and bKash hooks are not stopped by it) | a provider outage or incident; one merchant's broken credentials; a suspected fraud pattern |
| `payments.refunds` flag off | refunds (503 `refunds_disabled`) | captures, webhooks | a refund bug |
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
| A merchant paid (bKash) but billing did not notice | have the merchant open the invoice's pay link again (the open attempt is pulled and executed); if the money arrived outside the rail, use **manual reconciliation** below |
| A merchant paid by card but billing did not notice (lost webhook) | action `billing.sync_from_stripe` for the tenant (pulls and mirrors the Stripe subscription) |
| Manual invoice reconciliation (bank transfer, cash, bKash outside the pay link) | action **`billing.mark_invoice_paid {invoice_id, reference}`** (dangerous: `confirm: true` and a reason). It applies the payment exactly like a provider payment (`payment_ref = manual:<reference>`), ends dunning and lifts a billing suspension. Keep the bank or bKash transaction id in `reference`; it is audited |
| Forgive an invoice | **`billing.void_invoice {invoice_id, reason}`** (dangerous). Voiding the unpaid renewal ends dunning and lifts a billing suspension. A voided invoice keeps its number (numbers are gapless per rail and year) |
| Give a merchant time | **`billing.reactivate_tenant {days?, reason?}`**: lifts a billing suspension without payment, status `grace` until now + `days` (default `grace_days`); after that dunning suspends again. Or **`billing.extend_trial {days}`** for a Sola trial |
| Comp or migrate a plan | **`billing.set_plan {plan_code, reason?}`**: starts the plan now without payment (409 while an invoice is unpaid or for a Stripe-managed subscription: change it in Stripe, then sync) |
| Rehearse dunning | **`billing.run_dunning {as_of?, tenant_id?}`** (global): runs the sweep now and returns a report; `tenant_id` limits it to one workspace — always pass it with `as_of` on a shared stack, or every workspace is renewed, dunned and suspended as of that time; `as_of` (a future time) is refused in production |
| Stop suspensions platform-wide | flag `billing.suspend_on_nonpayment` off (dunning stops at grace); turn back on after the fix |
| Plans are advisory or enforced | flag `billing.enforce_entitlements` (default off): on, every plan change makes the plan's modules the workspace's enabled modules (identity, ops and billing are never disabled) |
| Change prices, trial length, dunning days, grace, issuer text | billing settings (global layer) `plans`, `trial_days_default`, `dunning_schedule_days`, `grace_days`, `issuer_bd`, `issuer_intl`. A broken catalog answers 503 `billing_settings_invalid` and degrades health instead of charging a wrong price. International prices are placeholders until set |

Invoice numbers are `SOLA-BD-<year>-<6 digits>` and `SOLA-INT-<year>-<6 digits>`, gapless per rail and year. Tax (Mushak / VAT, GST) is **not computed**: lines are net prices and the issuer's `tax_id` is a
setting; who issues which invoice per rail is ADR-0021 counsel item 1.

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

## 12. Limitations

* **Nothing live**: no sandbox run, no live credentials, four gates closed; the counsel items of ADR-0021 are open (tax per rail, revenue attribution across the two accounts, bKash subscription and platform terms, licensing,
  PCI confirmation, chargeback liability). Do not tell a merchant that cards or bKash payments work in production.
* bKash: no authorise / capture, no void, no payout API, no recurring (a pay link per cycle); Bangladeshi shoppers cannot pay by card (deliberate).
* Stripe plan changes open a replacement checkout (no `UpdateSubscription` in the port yet); resuming a cancellation goes through the customer portal.
* Disputes evidence is handled in the Stripe dashboard; there is no auto-drafted incident on provider error rate; `payments.webhook_events` has no retention job; a seeded demo attempt is unknown to the in-memory
  simulator (refunding it fails at the provider) — see [`payments.md`](../architecture/modules/payments.md) §12 and [`billing.md`](../architecture/modules/billing.md) §12.
* shield's advance delivery fee still uses the `wallet` kind (two code paths for bKash until it migrates).
