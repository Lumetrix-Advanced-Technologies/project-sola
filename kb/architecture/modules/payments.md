# payments — Owletly · Online payments module (Owletly platform family)

> Status: Living · Owner: payments team · Created 2026-12-01 · Last reviewed 2026-12-03 (Bangladesh card contingency: SSLCommerz, dormant; Stripe Connect on the merchant's own full Stripe account, no platform fee — D-587)
> Manifest: `services/core/internal/modules/payments/module.go` · Version: 0.1.0 · Tier: core
> Decision: [ADR-0021](../../adr/0021-payment-providers.md) (Accepted 2026-12-01) — Flow B. Related: ADR-0007, ADR-0008,
> ADR-0012, ADR-0014, ADR-0019, D-057 (pull-to-verify), D-059 / D-064 (kill switches), BUG-0190 (operator-only URLs).

## 1. Purpose

A shopper pays the **merchant** online — a prepaid order or an advance fee — straight into the merchant's **own**
account: its bKash merchant account in Bangladesh, **its own full Stripe account** (connected to the team's Stripe
Connect platform) elsewhere. The merchant is the seller and merchant of record; **Owletly never holds the money, takes no
cut and never sees card data** (Stripe-hosted Checkout only, SAQ A). Rails follow the workspace's **country pack** (ADR-0019): BD → bKash (cash on delivery stays the checkout
default and needs no provider; no cards for Bangladeshi shoppers at launch), every other country → Stripe first.

**Owletly's role (founders 2026-12-03, binding; D-587):** Owletly is a dashboard / management layer for business owners. It
never takes, holds, pools, routes or forwards a buyer's payment, takes no cut of it and is never the buyer's merchant
of record: every buyer payment goes straight into the business owner's **own** provider account under the owner's own
agreement with that provider; Owletly only provides the software (pages, orchestration, verification, records) and
shopper-facing pages present the business owner as the seller. Owletly's own revenue is subscriptions only (module
`billing`).

**Stripe Connect account type (D-587, BUG-0565; 2026-12-03).** Each international merchant gets a **Standard-equivalent**
connected account — Accounts v1 controller properties `controller[losses][payments]=stripe`, `controller[fees][payer]=account`,
`controller[requirement_collection]=stripe`, `controller[stripe_dashboard][type]=full` (no `type`; the research and Stripe
sources are in [`integrations/stripe-bd-cardholders.md`](../integrations/stripe-bd-cardholders.md) §8) — never Express,
which makes the platform (the team's Stripe account, held by Lumetrix) liable for the merchant's fraud, dispute and
negative-balance losses. Charges are **direct charges** (`Stripe-Account`) with **no application fee**: the merchant
pays Stripe's fees, handles refunds and disputes in its own full Stripe Dashboard, and Stripe — not the platform — bears
what the merchant's balance cannot cover. Owletly refuses to charge on any connected account that is not merchant-owned
(reason `reconnect_required`, §3 invariant 8); `platform_fee_bps` is capped at 0. Every rail's provider view carries a
`relationship` (account holder and seller = the merchant, `owletly_takes_cut: false`, a sentence for the merchant).

**Bangladesh card contingency (D-585 / D-586, founders 2026-12-03), built DORMANT** (§14): if bKash or Nagad rejects
Owletly, operators switch it off and Bangladeshi shoppers can pay by Visa / Mastercard through **SSLCommerz on the
merchant's own store**. Nothing changes for anyone until an operator switches `payments.bd_card_contingency` on.

Out of scope: merchant → Owletly subscriptions (module `billing`, Flow A); posting to the ledger (books consumes our
events). Since 2026-12-02 shield's advance fee is collected here (ADR-0021 staged plan step 4: purpose `advance_fee`,
ref `sales.order`; shield.md §3.1); only advances requested before that still finish on the deprecated `wallet` kind.

## 2. Manifest summary

| Field | Value |
|---|---|
| ID / Product / Name | `payments` / `owletly` / `Owletly · Online payments` (functional name, never a payments-led brand) |
| Colour | `#1C1917` (ink; parent family) |
| DependsOn | `identity` — `contracts.Workspace` (tenant profile + country pack, owners' e-mail for Stripe onboarding) |
| Permissions | `payments.read` (viewer and up), `payments.manage` (admin, owner: providers, settings, payment links, cancel), `payments.refund` (admin, owner) |
| Settings | `providers_enabled` (unset = the country pack's `ProvidersEnabledByDefault`: Bangladesh `[bkash]` — `[bkash, nagad]` from 2026-12-02 to 2026-12-07 —, elsewhere none) · `attempt_ttl_minutes` 30 · `platform_fee_bps` 0 (operator-only) · `statement_descriptor` "" · `return_base_url` (operator-only) · `connect_return_url` (operator-only) · `credentials.bkash.{app_key, app_secret, username, password, base_url (operator-only), mode}` · `credentials.nagad.{merchant_id, merchant_number, merchant_private_key (secret), pg_public_key, base_url (operator-only), mode}` (2026-12-02) · `credentials.sslcommerz.{store_id, store_passwd (secret), channels auto/cards/all, base_url (operator-only), mode}` (2026-12-03; writable only while the card contingency is on) · `stripe.{secret_key, publishable_key, connect_webhook_secret, api_version, mode, base_url}` (**global layer only**) |
| Flags | `payments.provider.bkash.enabled` true · `payments.provider.stripe.enabled` true · `payments.provider.sslcommerz.enabled` true (per-provider kill; `payments.provider.nagad.enabled` existed from 2026-12-02 until Nagad became Owletly's subscription rail only on 2026-12-07) · `payments.refunds` true · `payments.live_mode` **false** · `payments.bd_card_contingency` **false** (2026-12-03: the Bangladesh card contingency switch, global or per workspace) |
| Actions | `payments.reconcile_provider` {provider, since} · `payments.replay_webhook` {event_id} · `payments.expire_attempts` {as_of? — dev/test only, refused in production} · `payments.sync_connect_account` {} · `payments.sync_settlements` {since} — all tenant scope, none dangerous |
| Publishes | `payments.payment.{created,captured,failed,expired,cancelled,refunded}`, `payments.dispute.{opened,closed}`, `payments.settlement.recorded`, `payments.provider.{connected,disconnected}` |
| Consumes | none |
| Integrations | `payment.bkash`, `payment.nagad`, `payment.stripe`, `payment.sslcommerz` (dormant contingency, 2026-12-03) (kind `payment`, `internal/integrations/payment`; simulator by default) |
| Metrics | `payments_attempts_created_total{provider,purpose}`, `payments_attempts_finished_total{provider,status}`, `payments_webhooks_total{provider,result}`, `payments_refunds_total{provider,status}`, `payments_provider_errors_total{provider,op}`, `payments_amount_mismatch_total{provider}`, `payments_late_captures_total{provider}` |

## 3. Domain model

**Rail selection.** For each provider some pack offers (`bkash`, `nagad`, `stripe`) the tenant sees `available` (its
pack offers it), `enabled` (in `providers_enabled` and its kill flag on), `ready` and a `reason` when it cannot take a
new payment — first failing of `not_in_country_pack`, `provider_killed`, `disabled_for_tenant`,
`credentials_missing` (bKash, Nagad), `platform_not_configured` / `onboarding_incomplete` (Stripe), `disconnected`,
`live_mode_gated`. Readiness: bKash (or Nagad) credentials complete; Stripe platform keys present **and** the tenant's
connected account `charges_enabled`; in simulator mode every rail is ready (except an explicitly disconnected
connected account). A payment without a provider uses the pack default (bKash), else the first usable provider of the
pack. **Bangladesh: bKash** — offered by the pack, enabled by default (`providers_enabled` unset → the pack's
`ProvidersEnabledByDefault`), ready once the merchant's own credentials are saved (or in simulator mode); the shopper
pays on the checkout pay-first page and on shield's advance page, and the attempt records the provider. **Nagad is not a
shopper rail since 2026-12-07** (founders: "Nagad only for our subscriptions"; it was first-class next to bKash from
2026-12-02): it collects Owletly's own invoices in billing only. Each provider's `refund_mode` is `api` or `manual` (Nagad: no
refund API — invariant 8). Errors: not in pack → 422
`provider_unavailable`; killed or not enabled → **503 `provider_disabled`**; not ready → 422 `provider_not_ready`;
each carries `reason`.

**Attempt** (`payments.attempts`): one try at collecting `amount` for `(purpose, ref_type, ref_id)`; attempts of a
ref are numbered 1, 2, … and the provider idempotency key is `owletly:<tenant>:<purpose>:<ref_id>:<number>[:<op>]`
(ops `capture`, `void`, `refund-<seq>`). State machine (ADR-0021 + `cancelled`):

```mermaid
stateDiagram-v2
    [*] --> created
    created --> requires_action: hosted page opened
    requires_action --> authorised: payer approved (bKash, before execute)
    requires_action --> captured
    authorised --> captured
    requires_action --> failed
    requires_action --> cancelled: payer gave up / CancelAttempt
    requires_action --> expired: attempt_ttl_minutes
    authorised --> voided
    captured --> partially_refunded
    captured --> refunded
    partially_refunded --> refunded
    captured --> disputed
    disputed --> captured: won
    disputed --> refunded: lost (dispute_lost)
    failed --> [*]
    expired --> [*]
    cancelled --> [*]
    voided --> [*]
    refunded --> [*]
```

Invariants (tests in brackets):

1. **Paid only by the provider's record.** An attempt becomes `captured` only from a pull (`Retrieve` /
   `Capture` / `Void` result) — webhooks only say *which* object to pull; the payer's redirect never captures
   [`TestBkashCheckoutThroughTheSimulator`, `TestStripeConnectCheckoutAndWebhooks`].
2. **Amounts never come from the client.** Callers own the order truth; for `ref_type = sales.order` payments
   re-reads the order (`contracts.Orders`): same currency, `amount + already paid online ≤ total`, else 422
   `amount_mismatch` [`TestAmountsComeFromTheOrder`]. A provider record whose amount/currency differs from the
   attempt is not applied (`payments_amount_mismatch_total`), nor is a first capture that reports no positive amount
   (a Stripe Checkout Session `no_payment_required` with `amount_total` 0): it is `amount_mismatch`, never a capture
   of the attempt's full amount (BUG-0473) [`TestStripePaidSessionWithoutAmountIsNotACapture`].
3. **Idempotent creation.** Same `IdempotencyKey` + same request → the same attempt (an attempt whose provider call
   failed with an outage is resumed with the same provider key); different request → 422 `idempotency_key_reused`.
4. **Money is never dropped.** A capture reported after Owletly closed the attempt (cancel/expiry race) is recorded
   with `late_capture = true` and `payments_late_captures_total`; closed bKash attempts are never executed.
5. **`refunded + dispute_lost ≤ captured ≤ amount`** (DB CHECKs). One pending refund per attempt (partial unique
   index); refunds above `captured − refunded − dispute_lost` → 422 `refund_exceeds_captured` [`TestRefunds`].
6. **Disputes follow verified events only** (Stripe keeps a charge "disputed" after closing); a lost dispute is
   `dispute_lost`, never a refund [`TestDisputesSettlementsAndStats`].
7. **Refunds settle once.** A refund the provider reports (webhook pull) first settles Owletly's pending refund rows,
   then any remainder becomes a `origin = provider` refund (made in the provider's dashboard). The provider's refunded
   amount (`payment.Attempt.AmountRefunded`) is refunds only, like Stripe's `amount_refunded`: a lost dispute is never in
   it, so the pull compares it with Owletly's refunds alone (BUG-0442) [`TestStripeRefundAfterPartialLostDispute`].
8. **Manual refunds (Nagad, 2026-12-02).** A provider without a refund API (`Capabilities.ManualRefunds`) is never
   called: `Refund` records a `pending` refund with `origin = manual` (the attempt's money does not move in Owletly's
   records); the merchant refunds the payer in the Nagad merchant panel, then `POST /v1/payments/refunds/{id}/confirm
   {external_ref, note}` records it (`succeeded`, `payments.payment.refunded` → books posts the refund, sales and
   shield apply it) — or `/cancel {reason}`. The reconcile job never sends a manual refund to the provider.
   `refund_mode` (`api` | `manual`) is shown on providers and attempt details. Since Nagad left checkout (2026-12-07) no
   shopper provider has `ManualRefunds`; the path stays live for an SSLCommerz refund whose reference was lost, which the
   reconcile job hands to the merchant as a pending manual refund [`TestSSLCommerzRefundWhoseAnswerWasLost`; the Nagad
   test `TestNagadRefundsAreManual` was removed with the rail]. A manual refund carries the provider's reference as `external_ref` (as the SDK documents it and the event carries
   it; `provider_refund_id` stays, BUG-0539). A confirm or cancel whose refund was settled meanwhile (by the other, a
   second confirm, or a provider pull, which settles pending refunds of every origin without a reference) changes
   nothing and records no audit entry: it answers the refund unchanged when it ended the same way (idempotent), else 409
   `refund_not_manual_pending`, and a losing confirm never leaves its reference on the refund (BUG-0547)
   [`TestManualRefundConfirmThatLostToACancel`, `TestManualRefundCancelThatLostToAConfirm`,
   `TestManualRefundConfirmThatLostToAPull`].
9. **Only merchant-owned connected accounts take charges (D-587, 2026-12-03).** A Stripe connected account is usable
   only when Stripe reports the Standard controller values (`losses.payments=stripe`, `fees.payer=account`,
   `requirement_collection=stripe`, `stripe_dashboard.type=full`) or `type=standard` (an OAuth-connected account);
   anything else — Express, Custom, an unreported configuration — is mirrored with charges off, `status = restricted`,
   `last_error = account_not_merchant_owned` (reason `reconnect_required`, audited `payments.provider.account_refused`)
   whatever Stripe says about `charges_enabled`, and a failing refresh never clears that. `POST …/stripe/connect`
   then creates the merchant's own account in its place (idempotency key `owletly:<tenant>:account:<old acct>:1:replace`,
   audited `payments.provider.account_replaced`); events for the old account are ignored. No application fee is ever
   computed or sent (`application_fee` is always 0) [`TestStripeConnectRefusesPlatformLiableAccounts`,
   `TestStripeConnectNeverOnboardsAPlatformLiableAccount`, `TestPlatformFeeIsCappedAtZero`,
   `TestStripeConnectNeverSendsAnApplicationFee`].

## 4. Data

| Table | Purpose | Notes |
|---|---|---|
| `payments.provider_accounts` | the merchant's account per rail (mode, status pending/active/restricted/disabled, `external_account_id` acct_…, charges/payouts/details flags, capabilities, requirements, connected/disconnected/synced at) | RLS; unique (tenant, provider); **global** unique (provider, external_account_id) |
| `payments.attempts` | attempts (see §3): provider ids, amounts captured/refunded/dispute_lost, fee, application fee, net, settlement JSON (FX), next action, payment method (brand/last4/expiry only), return/cancel URLs, idempotency key + request hash, failure, timestamps, `version` | RLS; unique (tenant, idempotency_key), (tenant, purpose, ref_type, ref_id, number); global unique (provider, provider_ref) |
| `payments.refunds` | refunds per attempt (`seq`, provider refund id, status, origin owletly/provider/manual, external ref, reason — card numbers redacted) | RLS; one `pending` per attempt |
| `payments.webhook_events` | every received event: provider, event id, type, verified, account, object ref, attempt, **SHA-256 digest of the body** (no raw payload, no PII), status, error, process count | RLS; **global** unique (provider, event_id) = dedupe |
| `payments.settlements` + `settlement_lines` | payouts with gross/fees/net and their balance lines (linked to attempts) | RLS; unique (tenant, provider, payout id) |
| `payments.disputes` | chargebacks (open/won/lost/closed, provider status, reason, amount) | RLS; unique (tenant, provider, dispute id) |

Migrations: `0001_schema.sql` (schema), `0002_core.sql` (tables above, RLS, SECURITY DEFINER helpers
`payments.route_attempt`, `payments.route_account` — webhook routing by provider id, `payments.due_tenants` —
periodic sweeps, `payments.health_counts` — counts only), `0003_nagad.sql` (2026-12-02: `provider_accounts.provider`
may be `nagad`), `0004_nagad_first_class.sql` (2026-12-02: refund origin `manual`; backfill — a Bangladeshi
workspace whose explicit `providers_enabled` contains bkash gets nagad added, re-runnable as
`SELECT payments.backfill_nagad_enabled();`). No customer name/phone/email is stored: payer details go to the provider (prefill) and nowhere else.

## 5. API

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /v1/payments/providers` | read | providers with availability, enablement, readiness, reason, mode, capabilities, account; `simulated` |
| `POST /v1/payments/providers/{bkash\|stripe}/enable` · `/disable` | manage | writes `providers_enabled` (tenant layer) validated against the pack; syncs `provider_accounts`; audit |
| `POST /v1/payments/providers/stripe/connect` | manage | creates/reuses the merchant's **own full Stripe account** (Standard controller properties, D-587) with the **platform** key, returns `onboarding_url` (Stripe-hosted account link `account_onboarding`, or the TEST page), `relationship` and, when an account was replaced (a refused, not merchant-owned one; or one recorded in the other environment — a Stripe account while payments are simulated, a simulated one with Stripe; audit reason `account_other_environment`, BUG-0493), `replaced_account_id`; 503 `account_not_merchant_owned` if Stripe ever answered with another configuration (nothing stored) |
| `POST /v1/payments/providers/stripe/link` | manage | (2026-12-07, founders' C-15 option 2, D-1093) link the merchant's **existing** Stripe account: Stripe Connect OAuth authorise URL (`scope=read_write`, a signed state binding the workspace for 30 minutes, redirect `<return_base_url>/public/v1/payments/stripe/oauth`, client id `stripe.connect_client_id`); in simulator mode approved at once with a TEST Standard account. 503 `stripe_link_disabled` (flag `payments.stripe.link_existing`) / `stripe_connect_client_missing` |
| `GET /v1/payments/providers/stripe/status` | read | pulls the connected account from Stripe (charges / details / requirements and the controller properties: a non-merchant-owned account is refused, `reconnect_required`); 409 `account_other_environment` (last_error too, and the rail's reason `reconnect_required`) for an account recorded in the other environment — a simulated one while payments run on Stripe, or a Stripe one while they are simulated — which neither side knows: nothing is asked, Connect Stripe replaces it (BUG-0493) |
| `DELETE /v1/payments/providers/stripe/connect` | manage | stops using the account (it stays the merchant's at Stripe) |
| `GET /v1/payments/settings` · `PUT` | read · manage | masked view (secrets `••••••••1234`, platform account as presence only); partial update, masked placeholders keep stored secrets, null drops an override; 403 `setting_operator_only` / `setting_global_only` |
| `GET /v1/payments/attempts?status=&provider=&purpose=&ref_type=&ref_id=&from=&to=` | read | cursor page |
| `POST /v1/payments/attempts` | manage | payment link for a **sales order**: amount = order total − paid online (client `amount` only cross-checked → 422 `amount_mismatch`; 422 `nothing_due`) |
| `GET /v1/payments/attempts/{id}` | read | attempt + refunds + disputes + webhook trail |
| `POST /v1/payments/attempts/{id}/cancel` · `/sync` | manage | close an open attempt (void at the provider) · pull now |
| `POST /v1/payments/attempts/{id}/refund` {amount?, reason} | **refund** | 201 succeeded / 202 pending; 409 `refund_in_progress`; 422 `refund_exceeds_captured`, `payment_not_refundable`; 503 `refunds_disabled` |
| `GET /v1/payments/settlements` · `/{id}` · `/disputes` · `/webhook-events` · `/stats?from=&to=` | read | payouts with lines, chargebacks, received events, volume by provider/currency/status, fees, refund rate, conversion |

Public (`/public/v1/payments`, no credential, rate-limited): `GET /return/{token}` — the payer's landing page
after the provider: pulls (bKash `status=success` → execute; Stripe `?cancelled=1` → void + cancelled), then 303 to
the attempt's `return_url` (or `cancel_url` when failed/cancelled/expired) with `?status=&payment_attempt=` — a
hint, never proof. `GET /return/{token}/status` — polling view (no PII). `GET /sim/{token}` and
`GET /stripe/oauth?code=&state=` (2026-12-07) — Stripe's OAuth return: the state is verified (400
`stripe_link_state_invalid`), the one-time code exchanged once with the platform key (`POST connect.stripe.com/oauth/token`;
the deprecated access and refresh tokens are never stored), the account pulled and kept **only if it is the merchant's own
Standard account** (D-587; otherwise refused, audited `payments.provider.link_refused`, nothing stored), then 303 to
`connect_return_url?stripe=link&result=linked|not_merchant_owned|declined|failed|disabled`; audited
`payments.provider.linked` (with any account it replaced). `POST /sim/{token}/complete {outcome: approve|decline|cancel}` — the simulator TEST page API used by
`apps/checkout` (`/pay/sim/:token`) for **every** simulator session (payments, billing, Connect onboarding, and since
2026-12-03 billing's renewal confirmations — kind `invoice`, outcomes approve / cancel; since 2026-12-12 billing's customer
portal — kind `portal`, no outcomes, `redirect_url` back to the console from the signed token, BUG-0492);
**404 outside simulator mode** and for forged tokens. The return token is `base64url(v1 | attempt | tenant ⊕
mask | HMAC)` derived from `OWLETLY_LINK_SECRET` (never stored); it and the Stripe link state are verified with
`OWLETLY_LINK_SECRET`, then each `OWLETLY_LINK_SECRET_PREVIOUS`, so a rotation keeps them working (BUG-0479).

Hooks (`/hooks/payments`): `POST /stripe` — the Connect endpoint of the team's platform account:
`Stripe-Signature` verified with `stripe.connect_webhook_secret` **before parsing** (5-minute tolerance, rotation
via comma-separated secrets), tenant from the event's `account` only (`route_account`), 404 in simulator mode.
`POST|GET /bkash` — unsigned callbacks/notifications: routed by paymentID (`route_attempt`), always a hint →
execute/query. `POST /simulator` — simulator webhooks signed with a key derived from `OWLETLY_LINK_SECRET`; 404
outside simulator mode. Every event is persisted under its provider event id (duplicate → 200 `duplicate`), then
processed; a provider outage leaves it `failed` with a retry job and still answers 200. A redelivery of an event
whose processing failed (or stopped for more than 2 minutes) is processed again rather than dropped as a duplicate
(review 2026-12-02: an internal failure answered 500 for the provider to retry, but the retry was swallowed). Only the
module's kill switch refuses a routed hook (503, the provider retries); a suspended workspace or one whose payments
module is disabled still gets its captures, refunds and disputes recorded, because the money already moved (BUG-0472:
they were refused 403 and lost once the provider stopped retrying)
[`TestVerifiedWebhooksPersistForSuspendedOrDisabledWorkspaces`]. Card-like numbers in a
path or query of any payments route → 400 `card_data_rejected` (the access log never sees them).

## 6. Ports and integrations

| Port / integration | Direction | Notes |
|---|---|---|
| `contracts.Payments` | provides | `ListProviders`, `CreatePayment`, `GetAttempt`, `Refund`, `AttemptsFor` (added), `CancelAttempt` (added), `GetRefund` (added 2026-12-12: a refund's current state, with `PaymentRefund.failure_code` (additive), so shield can follow a refund answered as pending — only a success is published; BUG-0503) — for checkout (prepaid orders), sales (refunds), shield (advance fees since 2026-12-02: purpose `advance_fee`, ref `sales.order`; shield follows `payments.payment.*` of the attempts it created). Mutating methods refuse while the module is killed (D-064) |
| `contracts.Workspace` | consumes (identity) | profile + pack on every rail decision; owners' e-mail for Connect |
| `contracts.Orders` | consumes lazily (sales) | amount validation for `sales.order` refs; payment links; seeder |
| `contracts.Contacts` | consumes lazily (crm) | seeder only (find the demo prepaid orders) |
| `payment.bkash` | uses | merchant's own credentials (tenant settings); confirm-required (execute after approval), no void, no settlements API, unsigned callbacks |
| `payment.nagad` | uses | the wallet kind's Nagad client re-homed (2026-12-02): merchant's own credentials, no execute step (verify is authoritative), no void, **no refund API** (`ManualRefunds`: `Refund` records a PENDING manual refund the merchant makes in the Nagad merchant panel and confirms with Nagad's reference — `POST /v1/payments/refunds/{id}/confirm` / `cancel`), unsigned callbacks (pull-to-verify, D-057). **First-class** in Bangladesh since the founders' decision of 2026-12-02: enabled by default, ready once `credentials.nagad` is complete |
| `payment.sslcommerz` | uses | **Bangladesh card contingency, dormant** (2026-12-03, §14): the merchant's own SSLCommerz store (`credentials.sslcommerz`), raw HTTPS form calls, hosted page only (SAQ A; never "Easy Checkout"), `tran_id` = `S` + Crockford base32 of the attempt UUID (27 chars) = `provider_ref`; IPN `verify_sign` checked as a filter, then ALWAYS pulled (query by `tran_id` + Order Validation API, amount / currency / tran_id must match); no void / auth-capture / settlement / dispute API; refunds by API, `pending` until the refund-status query says `refunded` (`payment.RefundQuerier`, polled by the reconcile job); fee = amount − `store_amount` |
| `payment.stripe` | uses | **platform** key (global settings) + `Stripe-Account: acct_…` on every Flow B call (direct charges on the merchant's own account, **no application fee** — `PaymentRequest` has no fee field since 2026-12-03, D-587); Checkout Sessions, Connect onboarding of Standard-equivalent accounts (controller properties), signed webhooks, payouts |
| simulator | uses | one per provider name, mimicking its capabilities; TEST page, signed webhooks delivered to `/hooks/<owner>/simulator`; `Dispute`, `Payout`, `CompleteOnboarding` for tests and demos |

## 7. Events

Payloads carry ids, purpose, ref, provider, mode, status and amounts **only — never PII** (types in
`internal/contracts/payments.go`: `PaymentEvent`, `DisputeEvent`, `SettlementEvent`, `ProviderEvent`). Subject =
attempt id (dispute events: attempt id; settlement: settlement id; provider: provider name).

| Event | When | Payload (summary; the full payloads are in the [event catalog](../event-catalog.md) §3.14) |
|---|---|---|
| `payments.payment.created` | hosted session opened | `attempt_id, number, purpose, ref_type, ref_id, provider, mode, status, amount, amount_captured, amount_refunded, fee?, application_fee, net?, settlement?, failure_code?, late_capture?` |
| `payments.payment.captured` | money captured (pulled) | same; books posts Dr gateway clearing / Cr customer advance (ADR-0021 §9) — for purpose `advance_fee` this is the ONLY books posting of shield's advance fee (shield.advance_fee.paid of rail `payments` is ignored by books and sales: exactly once) |
| `payments.payment.failed` / `expired` / `cancelled` | closed without money (`cancelled` also for `voided`) | same |
| `payments.payment.refunded` | each refund that succeeded (Owletly's or the provider's) | same + `refund {id, attempt_id, amount, status, reason, created_at}` |
| `payments.dispute.opened` / `closed` | verified dispute events | `dispute_id, attempt_id, purpose, ref_type, ref_id, provider, status, outcome (won/lost/closed), reason, amount` |
| `payments.settlement.recorded` | a payout that is **paid** (pending / in-transit payouts are recorded and published once paid; failed or cancelled ones never) | `settlement_id, provider, provider_settlement_id, status, gross, fees, net, arrival_date, lines` |
| `payments.provider.connected` / `disconnected` | a rail starts / stops being able to take charges | `provider, mode, status, external_account_id?, reason?` |

Consumers key idempotency on the event id (inbox) and, for postings, `(payments, <attempt or settlement id>:<step>)`.
No ordering is guaranteed across attempts; within an attempt, `created` precedes `captured` (same transaction
order) and `refunded` events carry cumulative amounts. Historical seed rows publish nothing.

## 8. Settings, flags and actions

| Key | Kind | Default | Effect | Safe range / danger |
|---|---|---|---|---|
| `providers_enabled` | setting | unset = pack defaults (BD: bkash, nagad) | rails the merchant takes payments with; validated against the pack on every merchant write; `providers_enabled_default` in the view says the defaults apply | disabling one wallet keeps the other |
| `attempt_ttl_minutes` | setting | 30 | attempt expiry (Stripe sessions are clamped to ≥ 31 min / ≤ 24 h; Owletly voids them at its own expiry) | 5–1440 |
| `platform_fee_bps` | setting, operator-only | 0 | kept for compatibility; never applied | **capped at 0** (schema `maximum: 0` on every write path, the ops console's included; `validate` code `d587_no_platform_fee`): Owletly takes no cut of buyer payments (D-587). Since 2026-12-03 no application fee is computed or sent whatever is stored |
| `statement_descriptor` | setting | "" | name on the hosted page (≤ 22 chars, a letter, ≤ 12 digits: never card-like) | — |
| `return_base_url` | setting, operator-only | "" = owletly-core's public API origin (`OWLETLY_PUBLIC_API_URL`, else `OWLETLY_PUBLIC_BASE_URL`; dev `http://localhost:<port>`; BUG-0464, 2026-12-12) | public base URL of owletly-core for the return endpoint, the Stripe OAuth redirect and the SSLCommerz IPN | must be owletly-core's public URL; an operator's value wins |
| `connect_return_url` | setting, operator-only | "" = `<console>/payments/providers`, the console being `app.<domain>` of `OWLETLY_PUBLIC_BASE_URL` (dev `http://localhost:5173`) | where merchants land after Stripe onboarding | a merchant echoing the shown value writes nothing (never pinned in the tenant layer) |
| `credentials.bkash.*` | setting (secrets masked) | — | merchant's bKash credentials; `base_url` operator-only; `mode` test/live | live needs `payments.live_mode` |
| `credentials.nagad.*` | setting (private key masked) | — | merchant's Nagad credentials (2026-12-02); `base_url` operator-only (mirrors bKash's R11 rule) | live needs `payments.live_mode` |
| `credentials.sslcommerz.*` | setting (`store_passwd` masked) | `channels: auto`, `mode: test` | the merchant's own SSLCommerz store (2026-12-03); writes refused (422 `provider_unavailable`, reason `contingency_off`) while the contingency is off; `base_url` operator-only; `channels` auto = cards only while Owletly's direct bKash or Nagad can take payments, every store channel (cards and wallets) once both are off | live needs `payments.live_mode` and counsel |
| `payments.bd_card_contingency` | flag (global/tenant) | **false** | on → Bangladeshi workspaces are offered `sslcommerz` (method `card`) in `ListProviders`, settings, checkout and the advance-fee page; off → listed unavailable with reason `contingency_off` (Bangladesh only; other countries never see it); started attempts and their refunds always finish | switch on only when bKash or Nagad rejects Owletly (runbook) |
| `stripe.*` | setting, **global layer only** | `mode: test` | team's platform Stripe account (held by Lumetrix); tenant overrides are ignored | live needs `payments.live_mode` |
| `payments.provider.<name>.enabled` | flag (global/tenant) | true (bkash, nagad, stripe, sslcommerz) | off → new payments 503 `provider_disabled`; webhooks, pulls and refunds continue; the other wallet keeps working | — |
| `payments.refunds` | flag | true | off → refunds 503 `refunds_disabled` | — |
| `payments.live_mode` | flag | **false** | allows live credentials (sk_live_, bKash live) | turn on only after the ADR-0021 counsel items and the rail's sandbox run |
| actions | — | — | see §2; all idempotent (pulls, original idempotency keys) | — |

## 9. Operations (runbook)

| Question | Answer |
|---|---|
| Healthy? | `GET /ops/v1/modules` → payments health: `integrations_mode`, `platform_stripe_configured`, `platform_stripe_mode`, `live_mode_allowed`, `providers_killed`, counts (`open_attempts`, `overdue_attempts`, `pending_refunds`, `failed_webhooks`, `open_disputes`); degraded when attempts are overdue > 15 min or webhooks failed, or (production, BUG-0464) when `return_base_url` or `connect_return_url` still points at localhost (`unreachable_urls`). Metrics in §2. |
| Shopper paid but the order still waits | `GET /v1/payments/attempts/{id}` (webhook trail) → `POST …/sync`; or action `payments.reconcile_provider {provider}`. Missing Stripe webhooks: check the Connect endpoint secret (`stripe.connect_webhook_secret`) and `payments_webhooks_total{result="rejected"}`. |
| bKash shows paid, Owletly expired | by design bKash payments are executed only while the attempt is open; an approved-but-unexecuted bKash payment is not taken. A `late_capture` row means money moved after closure: refund or reconcile with the order. |
| Kill switches | module kill (D-059/D-064): routes 503, hooks 503 (providers retry), jobs skip the tenant, port mutations refuse; provider flag: only new payments stop. A suspended workspace or a disabled payments module does not stop hooks (BUG-0472): the workspace's API and shopper pages are refused, its providers' events are still recorded. |
| Stripe shows `reconnect_required` | the connected account is not the merchant's own full Stripe account (a pre-2026-12-03 Express test account; audit `payments.provider.account_refused`): Owletly never charges on it. The merchant clicks **connect** again → a new Standard-equivalent account (audit `payments.provider.account_replaced`); close the old test account in Stripe. Runbook §4. The same reason with `last_error = account_other_environment`: the account was recorded in the other environment (simulated vs Stripe, BUG-0493); **connect** again replaces it (audit reason `account_other_environment`). |
| Replay / repair | `payments.replay_webhook {event_id}` re-pulls the event's object (raw bodies are never stored); `payments.expire_attempts` (an attempt the provider no longer knows — never created there, purged, or a simulator restarted without `OWLETLY_SIM_STATE_DIR` (with it the simulator keeps its attempts and refunds across restarts, BUG-0861) — is closed: nothing can be captured on it; an outage keeps it open); `payments.sync_settlements {since}`; `payments.sync_connect_account`. |
| Jobs | `payments.expire_attempts` every 1 min · `payments.reconcile_pending` every 5 min (open attempts not synced for 2 min, pending refunds re-sent with their original keys) · `payments.sync_settlements` every 6 h · `payments.refresh_connect` every 1 h (in simulator mode a connected account the simulator lost — a restart without `OWLETLY_SIM_STATE_DIR`, an emptied directory — is first restored from the workspace's row, so it does not fail with `not_found`; an account recorded in the other environment is skipped without a warning, its row says `account_other_environment`; BUG-0493) · `payments.process_webhook` (retry of a webhook whose pull failed; 10 attempts). Tenants come from `payments.due_tenants`. |
| bKash or Nagad rejects Owletly | runbooks/payments.md "If bKash or Nagad rejects us — the card contingency": kill the rejected wallet, switch `payments.bd_card_contingency` on, merchants connect their own SSLCommerz store and enable it; health shows `bd_card_contingency`. |
| Go live on a rail | close the ADR-0021 counsel items + sandbox run (Stripe: confirm in test mode that `POST /v1/accounts` with the Standard controller properties returns `type=standard`, and that Lumetrix's platform profile is "SaaS, Stripe handles pricing"), set the platform keys (global layer), register the Connect webhook endpoint `https://<core>/hooks/payments/stripe` (events: checkout.session.*, payment_intent.*, charge.refunded, charge.dispute.*, account.updated, payout.paid) with the pinned API version, then flip `payments.live_mode`. |

## 10. Security and privacy

* **No card data** (SAQ A): hosted pages only; only brand/last4/expiry stored. Card-like numbers (13–19 digits,
  Luhn) are redacted from every free-text field before storage or provider calls, rejected in settings and in any
  path/query, and the module logger redacts them from every record (`cardsafe.go`) [`TestCardNumbersAreNeverLogged`].
* **Webhooks**: verify before parse (Stripe HMAC with tolerance; simulator HMAC); unsigned bKash = hint + pull;
  dedupe by event id; routing by provider-issued ids through SECURITY DEFINER functions — metadata `owletly_tenant`
  is never trusted for Stripe; Connect events must name the tenant's own account.
* **Secrets**: merchant credentials are write-only settings, masked in every response and the audit trail; the
  platform Stripe account is global-only and invisible to merchants; URLs Owletly calls or redirects to are
  operator-only (BUG-0190 pattern).
* **RLS** on every table; webhook ingress and sweeps use only routing functions that return tenant ids.
* **Live money gated** by `payments.live_mode` (default off) and by the adapters' `live_enabled`.
* **SSLCommerz** (contingency): credentials travel in query strings on its GET APIs — the adapter never logs a URL and
  strips the URL from transport errors (`TestSSLCommerzNeverLeaksCredentials`); its hosted page URL must be on the
  configured SSLCommerz host (no open redirect); the browser return is a form POST whose body is never read; an IPN
  with a missing or wrong `verify_sign` or another store's `store_id` → 401, and a valid one is still only a hint.
* No PII in tables or events (payer details go to the provider only).

## 11. Testing

Linking an existing Stripe account (2026-12-07): `connect_link_test.go` — the authorise URL (client id, read_write, redirect,
signed state), an Express account refused and not stored, a Standard account linked and ready, audit rows without tokens, a
reused code failing, forged and tampered states 400, viewers 403, the kill switch 503, the simulator path (approved at once,
single-use code, Bangladesh without Stripe); adapter `subscription_update_test.go` (OAuth URL and token exchange, a mode
mismatch refused). The simulator's `UpdateSubscription` behaves like Stripe with idempotency keys (2026-12-08): a refusal
(`FailWith("subscription_update", ErrDeclined)`, not an outage) is stored under its key and replayed to the same key, and
the key reused with other parameters is `ErrIdempotencyConflict` — so billing's key policy after a decline is tested
(`TestDeclinedCardRailChangeCanBeRetried`).

`OWLETLY_TEST_DATABASE_URL=… go test -p 2 ./internal/modules/payments/...` — unit tests (Luhn/redaction, return
tokens, settings rules, schema/defaults, state helpers) and DB integration tests with testkit: rails per pack and
kill switch; bKash flow through the simulator (TEST page, signed hint, execute, return redirect, idempotency,
events without PII); decline/cancel/expiry; refunds (permission, limits, flag, single event per refund); amount
validation against orders; tenant isolation; Stripe Connect + Checkout + webhooks in **live mode against an
httptest fake Stripe** (forged/expired/tampered/replayed signatures, duplicate events, direct-charge headers, the
Standard controller form fields on account creation and **no `application_fee_amount` in any request** (D-587),
refused Express accounts and their replacement, `platform_fee_bps` capped at 0, refunds, disputes, live gate); settings masking and operator-only keys; card numbers never
logged; disputes, settlements, stats, ops actions, reconcile job, Connect onboarding in the simulator; idempotent seed;
Nagad first-class (enabled by default in BD, absent elsewhere; approve / decline / expiry through the simulator; kill
switch per provider; manual refunds confirm / cancel — `nagad_test.go`); the card contingency (`sslcommerz_test.go`: dormant by
default and invisible outside Bangladesh, per-workspace switch, merchant store credentials and operator-only base_url,
approve / decline / expire / below-minimum through the simulator, pending refund completed by the reconcile job, kill
flag, switch-off keeps started payments refundable; live adapter against an httptest fake SSLCommerz: forged / unsigned
/ replayed IPNs change nothing, a validation with another amount is refused, form-POST return pulls, refund status
polling). shield's tests drive
the advance fee through this module and its simulator (shield.md §11).

## 12. Known limitations and open questions

| Limitation / question | Impact | Owner | Tracking |
|---|---|---|---|
| Two concurrent attempts for one order can both be paid (only paid attempts count toward the order total) | rare over-collection; refund manually | payments + checkout | checkout should cancel the previous attempt (`CancelAttempt`) before opening a new one |
| `statement_descriptor` is not sent to Stripe (the kind's `PaymentRequest` has no field) | descriptor only labels the hosted page line | payment kind | change request in the report |
| Stripe refund failures after `pending` are seen only by the reconcile job (adapter maps no `charge.refund.updated`) | delay ≤ 5 min | payment kind | change request |
| Webhook events are kept indefinitely (digests only) | table growth | payments | add a retention job |
| No auto-drafted incident on provider error rate (ADR-0021 §10) | ops watches metrics/health | ops + payments | next phase |
| Seeded historical attempts are unknown to the in-memory simulator (refunds of them fail at the provider) | demo only | payments | — |
| Counsel items (tax, settlement attribution, bKash terms, licensing, PCI, chargebacks) | live traffic blocked | founders / counsel | ADR-0021 |
| Connect: merchants who already have a Stripe account cannot link it by OAuth yet (Connect always creates a new Standard-equivalent account; an OAuth-connected `type=standard` account would already be accepted) | merchant may hold two Stripe accounts | payments | stripe-bd-cardholders.md §8.4; gap 2026-12-03 |
| Connect: Accounts v1 controller properties, not Accounts v2 (Stripe's current recommendation for new SaaS platforms) | none today (v1 stays supported) | payments | stripe-bd-cardholders.md §8.4 [ST19] |
| Connect: never run against Stripe test mode; the Standard controller request and Lumetrix's platform profile ("Stripe handles pricing", SaaS) are unconfirmed there | live traffic blocked | payments + founders | ADR-0021 counsel item 6; research §10 Q-F3 |
| `platform_fee_bps` capped by the settings schema: the ops console shows the schema's generic "must be <= 0" plus the field description citing D-587 (jsonschemax has no per-field message) | cosmetic | platform | gap 2026-12-03 |
| SSLCommerz: no dispute / settlement API — chargebacks and payouts surface only in the merchant panel and the bank statement; no `disputed` state is opened automatically | merchant handles chargebacks with SSLCommerz | payments + books | kb/architecture/integrations/sslcommerz.md §9, §14 |
| SSLCommerz: a second paid try under one `tran_id` is reported (`sslcommerz_paid_transactions` in the pulled metadata) but not recorded as a second payment | rare; investigate in the merchant panel | payments | gap reported 2026-12-03 |
| SSLCommerz: `risk_level = 1` payments are captured like any other (no shield hold yet) | merchant reviews risky card payments itself | shield + payments | research §8 proposal |
| SSLCommerz: shopper address / e-mail are sent only when the order has them (`cus_add1`, `cus_city` never) — the sandbox must confirm SSLCommerz accepts that | session may be refused | payments | research Q-S4 |
| SSLCommerz: a refund SSLCommerz accepted without returning `refund_ref_id` (its first answer was lost; a retry answers `processing` with no reference) can never be polled. Since the review of 2026-12-03 it becomes a pending **manual** refund (audit `payments.refund.manual_required`, reason `provider_reference_lost`): never re-sent; the merchant confirms it with SSLCommerz's reference from the merchant panel (or cancels it) | merchant confirms by hand | payments | review 2026-12-03 (`TestSSLCommerzRefundWhoseAnswerWasLost`) |
| SSLCommerz: changing a workspace's `store_id` while card attempts are open — the pull then asks the NEW store, so a payment made at the old store is never seen (no false capture: a `tran_id` is unique per attempt) | rare lost late capture; check the old store's panel | payments | review 2026-12-03 |

## 13. Change history

| Date | Change | PR / ADR |
|---|---|---|
| 2026-12-01 | Module built: rails by pack, bKash + Stripe Connect, simulator TEST page API, webhooks, refunds, disputes, settlements, jobs, actions, seed | ADR-0021 |
| 2026-12-02 | shield's advance fee collected through `contracts.Payments` (ADR-0021 step 4); `payment.nagad` adapter (wraps the wallet Nagad client), `credentials.nagad`, migration 0003; Nagad simulator mimics Nagad (no execute, no refunds) | ADR-0021, shield.md §3.1 |
| 2026-12-03 | **Bangladesh card contingency, dormant** (D-585 / D-586): `payment.sslcommerz` adapter + simulator, flag `payments.bd_card_contingency` (default off), `credentials.sslcommerz`, reason `contingency_off`, IPN hook `/hooks/payments/sslcommerz`, POST return, refund-status polling (`payment.RefundQuerier`), migration 0005 (provider_accounts constraint) | D-585, D-586, D-587 |
| 2026-12-04 | **Provider credentials sealed at rest** (D-745 extended): merchant bKash / Nagad / SSLCommerz secrets and the platform Stripe keys are stored sealed by `platform/vault` inside the settings documents (`payments:<setting path>`, bound to the workspace; `uuid.Nil` for the global layer); `UpdateSettings` seals before storing (write-only API unchanged), reads open them; the data migration of existing plaintext values is the sweep `SealStoredCredentials` (worker start, job `payments.seal_credentials` every 10 minutes for ops-editor writes, action `payments.seal_credentials`), which also re-wraps values sealed with an old vault key. `store_passwd` schema max length 1024 (sealed form; plaintext still ≤ 30) | owletly connect run 2, [runbooks/connect.md](../../runbooks/connect.md) §11 |
| 2026-12-05 | Reliability review: provider secrets may be up to **4096 characters as typed** (a 4096-bit Nagad RSA key in PEM is about 3,300) — the schema limit is the sealed form's (`vault.SealedLen(4096)`) and the plaintext limit is checked before sealing (400, field `credentials.<provider>.<key>` `too_long`, "got N" = the length typed); before, a 3,272-character key failed the 4,096 limit once sealed. The sealing sweep (`payments.seal_credentials`, `connect.rewrap_secrets`) goes on past a workspace whose layer cannot be sealed: logged, counted (`SealResult.failed`) and returned joined at the end (before, one bad layer stopped the sweep for every workspace after it, so an old vault key could never be retired) | `TestLongSecretsAndSweepPastFailures` |
| 2026-12-03 | Review of the card contingency: the SSLCommerz adapter refuses the sandbox host in live mode and the live host in test mode whatever the case, port or path of an operator's `base_url`; a refund accepted without `refund_ref_id` (`payment.RefundReferenceLost`) becomes a pending manual refund instead of being re-sent forever | review 2026-12-03 |
| 2026-12-03 | **Stripe Connect on the merchant's own full Stripe account** (D-587, BUG-0565 / BUG-0566): accounts created with the Standard controller properties instead of `type=express`; non-merchant-owned accounts refused for charges (reason `reconnect_required`) and replaced on the next connect; `payment.PaymentRequest` loses its application-fee field, `platform_fee_bps` capped at 0; providers and connect results carry `relationship`; simulator accounts are Standard-equivalent; TEST page kind `invoice` for billing's 3-D Secure renewals. No migration (nothing live) | D-587 |
| 2026-12-02 | Founders' decision: **Nagad first-class** next to bKash in Bangladesh — enabled by default (pack `ProvidersEnabledByDefault`, flag default on), manual refunds (origin `manual`, confirm / cancel endpoints, `refund_mode`), migration 0004 (backfill) | founders 2026-12-02 (supersedes the "off by default" decision point) |
| 2026-12-07 | **Nagad is Owletly's own subscription rail only** (founders, 2026-12-07: "Nagad only for our subscriptions"): the Bangladesh pack offers shoppers bKash (and cash on delivery at checkout; cards only under the dormant contingency); Nagad is no longer listed, enableable (`/providers/nagad/*` 404) or payable, its kill flag is gone; migration `0006_nagad_subscriptions_only.sql` (`payments.remove_nagad_from_checkout()`) removed it from every stored `providers_enabled`. The adapter stays (billing collects Owletly's invoices by Nagad); a Nagad attempt or manual refund started before still finishes. Tests: `TestNagadIsNotAShopperRail`, `TestRailsFollowTheCountryPack` | founders 2026-12-07, [alpha runbook](../../runbooks/alpha.md) §8 |

* 2026-12-07 — linking an EXISTING Stripe account at launch (founders' C-15 option 2, D-1093; alpha-plan P2f): Stripe Connect
  OAuth (`POST /v1/payments/providers/stripe/link`, public return `/public/v1/payments/stripe/oauth`), only merchant-owned
  Standard accounts kept (D-587), setting `stripe.connect_client_id`, flag `payments.stripe.link_existing`; payment port
  `payment.AccountLinker` (Stripe and simulator) and `payment.SubscriptionUpdater` (billing's in-place plan and module changes).
* 2026-12-12 — payment port: `payment.SubscriptionResumer` (Stripe `cancel_at_period_end=false` and simulator; billing's
  resume, BUG-0440); `Attempt.AmountRefunded` is defined as refunds only, like Stripe's `amount_refunded` — the simulator no
  longer adds a lost dispute to it, and the pull compares the provider's refunded amount with Owletly's refunds alone
  (before, it subtracted `amount_dispute_lost`, so after a partial chargeback a refund made in the Stripe dashboard was
  missed; BUG-0442, `TestStripeRefundAfterPartialLostDispute`); the simulator's customer portal is a signed single-segment
  TEST page token (kind `portal`) instead of `/pay/sim/portal/<customer>`, which the checkout app never served (BUG-0492).
* 2026-12-12 — BUG-0463, 0464, 0472, 0473, 0475, 0491: a TEST page whose session carries no amount (onboarding, the
  customer portal, an invoice without its amount) says zero in its owner's currency instead of BDT — billing's pages in
  the pack's billing currency, the merchant's in the workspace's currency, ISO 4217 `XXX` (no currency) when the
  workspace is unknown (a portal of a customer without a subscription, or the profile cannot be read) or names no currency (`TestSimCurrency`); `return_base_url` and `connect_return_url` default to "" and resolve from the deployment
  (`OWLETLY_PUBLIC_API_URL` / `OWLETLY_PUBLIC_BASE_URL`, config `APIBaseURL` and `ConsoleBaseURL`) instead of localhost
  dev ports (an operator's localhost value on a production deployment degrades health: `unreachable_urls`); hooks refuse only on the kill switch, not for a suspended workspace or a disabled module; a first capture
  with no positive amount is `amount_mismatch`; migration `0007_tenant_fk` gives every tenant table its foreign key to
  `platform.tenants`; Connect Stripe replacing the simulator-mode placeholder row no longer publishes
  `payments.provider.disconnected`.
* 2026-12-12 — BUG-0493: in simulator mode the status page, the hourly `payments.refresh_connect` and Connect Stripe
  restore a connected account the Stripe simulator lost at a restart from the workspace's `provider_accounts` row
  (`payment.Simulator.RestoreAccount`; a refused account comes back refused), so they no longer fail with `not_found`
  every hour and a pending onboarding can be finished after a deploy (`TestSimConnectAccountLostAtRestart`). Only a
  row recorded in simulator mode is restored: Connect Stripe replaces an account recorded in the other environment (a
  Stripe account recorded in test or live mode while payments are simulated, or a simulated one with Stripe) with this
  environment's own account instead of copying it into the simulator and relabelling its row (audited
  `payments.provider.account_replaced`, reason `account_other_environment`; no `disconnected` event;
  `TestStripeConnectReplacesASimulatedAccount`). Until then such an account takes no charge, in simulator mode too
  (reason `reconnect_required`), its status pull answers 409 `account_other_environment` without asking either side, and the
  hourly refresh skips it instead of warning every hour.
  BUG-0505: the bKash wallet adapter maps bKash's refund error codes — 2071 → `refund_window_closed`, 2023 →
  `insufficient_provider_balance`, any other → a rejection with bKash's message — which payments records as the
  refund's `failure_code` and returns (before: a bare `refund_failed`); the console says the next step for both, also
  on the payment's timeline (an automatic refund's refusal shows only there). BUG-0479: return links and the Stripe link
  state are also verified with `OWLETLY_LINK_SECRET_PREVIOUS` (rotation overlap; `TestReturnLinksSurviveALinkSecretRotation`).
* 2026-12-12 — BUG-0539: refunds in the HTTP API carry `external_ref` for manual refunds (derived from
  `provider_refund_id`, no new column). BUG-0547: a manual refund's confirm or cancel that loses a race with the other
  answers 409 `refund_not_manual_pending` without an audit entry (`finishRefund` reports whether it settled the refund);
  one that loses to a provider pull changes nothing either: `finishRefund` never writes a manual refund's reference on a
  refund settled meanwhile (review, 2026-12-13).
* 2026-12-08 — console (apps/console, Payments → Providers): the Stripe card offers "Link an existing account" next to
  creating a new one (manage permission); the owner goes to Stripe's own page and the return (`?stripe=link&result=…`)
  says in words what happened — linked, not the merchant's own Standard account (refused, D-587), declined, failed or
  switched off — and is removed from the address (`modules/payments/components/ProviderCards.tsx`, tests in
  `modules/payments/pages/pages.test.tsx`).

## 14. The Bangladesh card contingency (SSLCommerz, dormant)

Decisions D-585 / D-586 (founders 2026-12-03); research `kb/architecture/integrations/sslcommerz.md`; runbook
`runbooks/payments.md` "If bKash or Nagad rejects us — the card contingency".

| Aspect | Behaviour |
|---|---|
| Who is paid | the **merchant**, on SSLCommerz's hosted page under the merchant's own store and Merchant Enrollment Form; SSLCommerz settles to the merchant's own bank account. Owletly creates the session with the merchant's credentials, verifies, records and refunds on the merchant's instruction — no application fee, split or payout exists |
| Gate | country pack BD lists `sslcommerz` in `CheckoutPaymentProvidersGated` and `card` in `CheckoutMethodsGated`; payments applies `Pack.WithCheckoutContingency()` only while `payments.bd_card_contingency` is on for the workspace (global or tenant layer). Off: `ListProviders` shows `sslcommerz` unavailable with reason `contingency_off` (Bangladesh only), enable / credentials writes / payments are refused 422 `provider_unavailable`. Other packs never list it |
| On | the merchant saves `credentials.sslcommerz.{store_id, store_passwd}` and enables the provider (never enabled by default, never the default provider); checkout offers "Pay now by card (Visa / Mastercard)" with a note that the shop is paid directly; shield's advance page offers "Card (Visa / Mastercard)" next to bKash / Nagad. The per-provider kill flag `payments.provider.sslcommerz.enabled` stops new card payments; bKash / Nagad keep their own kill flags |
| Verification | IPN (`POST /hooks/payments/sslcommerz`, routed by `tran_id`) and browser returns (`POST /public/v1/payments/return/{token}`) are hints; capture only after the transaction query + Order Validation API with the tenant's credentials (tran_id, BDT, initiation amount = settled amount, then payments' own amount check) |
| Amounts | BDT only, 10.00 – 500,000.00 per transaction (refused before any call otherwise) |
| Refunds | API (partial allowed), `refund_trans_id` derived from the idempotency key; the refund stays `pending` until the reconcile job's status query reports `refunded` (`cancelled` = failed); then `payments.payment.refunded` |
| Books | captures to 1155 "Card & gateway clearing (SSLCommerz)"; SSLCommerz's fee (amount − `store_amount`) posted at capture to 6310 (books setting `capture_fee_providers`) |
| Switching off again | new card payments stop at once; attempts already started finish and stay refundable |
| Live money | needs `payments.live_mode` and the counsel items of D-586 (legal §8 Q14, decision report P1-16) plus the SSLCommerz questions Q-S1…Q-S7 |
