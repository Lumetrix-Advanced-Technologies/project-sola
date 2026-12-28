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
Counter sales are not this module's either: owlERP POS records the cash, bKash and card payments a cashier takes on the
merchant's own QR, number or terminal, without any provider call, and books matches them to the merchant's own
statements ([pos.md §3.1](pos.md), D-1679).

## 2. Manifest summary

| Field | Value |
|---|---|
| ID / Product / Name | `payments` / `owletly` / `Owletly · Online payments` (functional name, never a payments-led brand) |
| Colour | `#1C1917` (ink; parent family) |
| DependsOn | `identity` — `contracts.Workspace` (tenant profile + country pack, owners' e-mail for Stripe onboarding) |
| Permissions | `payments.read` (viewer and up), `payments.manage` (admin, owner: providers, settings, payment links, cancel), `payments.refund` (admin, owner) |
| Settings | `providers_enabled` (unset = the country pack's `ProvidersEnabledByDefault`: Bangladesh `[bkash]` — `[bkash, nagad]` from 2026-12-02 to 2026-12-07 —, elsewhere none) · `attempt_ttl_minutes` 30 · `platform_fee_bps` 0 (operator-only) · `statement_descriptor` "" · `return_base_url` (operator-only) · `connect_return_url` (operator-only) · `credentials.bkash.{app_key, app_secret, username, password, base_url (operator-only), mode, api_version (operator-only, and a workspace's own value cannot be dropped by the merchant: v1.2.0-beta default / v2, 2026-12-18, §16), ipn_topic_arn (§16)}` · `credentials.nagad.{merchant_id, merchant_number, merchant_private_key (secret), pg_public_key, base_url (operator-only), mode}` (2026-12-02) · `credentials.sslcommerz.{store_id, store_passwd (secret), channels auto/cards/all, base_url (operator-only), mode}` (2026-12-03; writable only while the card contingency is on) · `stripe.{api_version, base_url, connect_client_id}` (**global layer only**; the account's keys are `OWLETLY_STRIPE_*` in the server environment, never settings — the `secret_key`, `publishable_key`, `connect_webhook_secret` and `mode` fields were removed on 2026-12-22, CRED-2, and migration 0012 cleared stored values) |
| Flags | `payments.provider.bkash.enabled` true · `payments.provider.stripe.enabled` true · `payments.provider.sslcommerz.enabled` true (per-provider kill; `payments.provider.nagad.enabled` existed from 2026-12-02 until Nagad became Owletly's subscription rail only on 2026-12-07) · `payments.refunds` true · `payments.live_mode` **false** · `payments.bd_card_contingency` **false** (2026-12-03: the Bangladesh card contingency switch, global or per workspace) |
| Actions | `payments.reconcile_provider` {provider, since} · `payments.replay_webhook` {event_id} · `payments.expire_attempts` {as_of? — dev/test only, refused in production} · `payments.sync_connect_account` {} · `payments.sync_settlements` {since} · `payments.set_provider_override` {providers, reason} · `payments.clear_provider_override` {reason} (2026-12-18, BUG-0481: the operator override, §15) · `payments.resolve_review` {attempt_id, reason} (2026-12-19, review of BUG-1006: closes an attempt held for review, invariant 2; **dangerous**, needs confirm) — all tenant scope, only `payments.resolve_review` dangerous; `payments.open_live_rail` {provider, sandbox_run, reason?} and `payments.close_live_rail` {provider, reason} (global, **dangerous**; 2026-12-22, beta plan A5: the live-rail record the gates read, §8) |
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
   of the attempt's full amount (BUG-0473) [`TestStripePaidSessionWithoutAmountIsNotACapture`]. An **open** attempt
   whose record says money was taken and kept (`keepsMoney`: a paid status other than refunded in full) for another
   amount or currency, **or without its amount** (a bKash, Nagad or SSLCommerz query answering paid with no usable
   amount: the money was taken, only not how much), is **held for review once** (`holdForReview`, in the transaction
   that refused the record, BUG-1006, 2026-12-19): `failure_code amount_mismatch` and its pull time are recorded, the
   metric and the audit entry `payments.attempt.needs_review` (remote status, amount, captured, refunded) count it once,
   and the expire and reconcile jobs no longer pull it (it used to be pulled every minute on bKash, Nagad and
   SSLCommerz, failing the expire job for the tenant and adding to the metric each time). It stays open, nothing is
   applied or dropped; a cancel pulls it first on every provider (Stripe too), so it is not closed while its provider
   says money was taken (422 `amount_mismatch`). A webhook whose pull holds (or finds held) the attempt is recorded
   `processed`, since the hold is the item ops reviews; recorded `failed`, it kept `failed_webhooks` and health degraded
   after the review closed the attempt, a replay pulling the same record. A disagreeing record that no attempt holds
   still fails its webhook (`error amount_mismatch`). The hold ends in four ways (the last three audited):
   * any matching record (a webhook, the merchant's sync, `payments.reconcile_provider`), whatever its status (an
     authorisation too), applies as usual [`TestAmountMismatchIsHeldForReviewOnce`,
     `TestMatchingAuthorisationEndsTheReviewHold`, `TestStripeMismatchAroundTheClose`];
   * a disagreeing record **refunded in full** (the merchant refunded the wrong amount in the provider's panel), found
     by any pull (the cancel, the sync, the reconcile job for one never held), closes the attempt as `failed`
     (`failure_code amount_mismatch` kept, `payments.payment.failed`, audit `payments.attempt.review_closed`
     resolution `refunded_at_provider`): nothing is kept against it and that provider payment can no longer pay it
     [`TestRefundedMismatchEndsTheReview`];
   * a record that no longer says money was taken (or a provider that no longer knows the payment) releases it
     (audit `payments.attempt.review_released`); it then expires as usual [`TestHoldEndsWhenTheProviderNoLongerReportsMoney`];
   * an operator who settled the other amount with the merchant closes it with `payments.resolve_review {attempt_id,
     reason}` (dangerous: confirm; the provider is pulled first and a record that agrees now is applied instead; a pull
     that fails does not stop it): `failed`, `failure_code amount_mismatch` kept, `failure_message` "closed after
     review: <reason>", `payments.payment.failed`, audit `payments.attempt.review_closed` resolution `operator`. Nothing
     is refunded or voided by it, and a capture the provider reports later is still recorded as a late capture
     [`TestResolveReviewClosesAHeldAttempt`]. A wallet's record of another amount is never corrected, so before this
     (review of BUG-1006) such an attempt stayed open and health degraded for good.

   A disagreeing record that took no money (an unpaid one of another amount, or a Stripe Checkout Session with nothing
   to charge, `no_payment_required` with `amount_total` 0, which the adapter marks `payment.Attempt.NothingCharged`)
   holds nothing: it is counted each time it is reported, and the attempt keeps its expiry and is closed at it as usual
   (`closeOpen` applies only a record that took money, `movedMoney`) [`TestAmountMismatchWithoutMoneyTakenIsNotHeld`,
   `TestStripeSessionWithNothingPaidStillExpires`].
3. **Idempotent creation.** Same `IdempotencyKey` + same request → the same attempt (an attempt whose provider call
   failed with an outage is resumed with the same provider key); different request → 422 `idempotency_key_reused`.
4. **Money is never dropped.** A capture reported after Owletly closed the attempt (cancel/expiry race) is recorded
   with `late_capture = true` and `payments_late_captures_total`; closed bKash attempts are never executed.
5. **`refunded + dispute_lost ≤ captured ≤ amount`** (DB CHECKs). One pending refund per attempt (partial unique
   index); refunds above `captured − refunded − dispute_lost` → 422 `refund_exceeds_captured` [`TestRefunds`].
   **One provider call per refund at a time (BUG-1002, 2026-12-18).** `sendRefund` claims the refund before calling
   the provider (`refunds.sending_since`, set under the row's lock); a recorded answer ends the claim, and so does a
   retryable error (the call did not reach the provider, or reached one that honours the key). While a claim is younger
   than 5 minutes (`refundInFlight`) nothing else sends the refund: not the reconcile job, not the ops action
   `payments.reconcile` (cutoff now). An older claim is a call that ended without its answer recorded (the process
   killed, a failed write, `refund_exceeds_captured` after a chargeback lost meanwhile): the refund is sent again only to
   a provider with `Capabilities.RefundIdempotent` (Stripe, SSLCommerz, the simulator's own provider), and on bKash it
   is handed to the merchant (pending manual refund, reason `provider_outcome_unknown`)
   [`TestBkashRefundAnsweredButNotRecordedIsNeverSentAgain`, `TestBkashRefundInFlightIsNotSentAgainByTheOpsReconcile`,
   `TestStaleRefundClaimIsSentAgainToAnIdempotentProvider`].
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
| `payments.attempts` | attempts (see §3): provider ids, amounts captured/refunded/dispute_lost, fee, application fee, net, settlement JSON (FX), next action, payment method (brand/last4/expiry only), return/cancel URLs, idempotency key + request hash, failure, timestamps, `version`; `provider_api` (2026-12-19: the provider API the attempt was made on, bKash `v1.2.0-beta` / `v2`; NULL = the default; §16) | RLS; unique (tenant, idempotency_key), (tenant, purpose, ref_type, ref_id, number); global unique (provider, provider_ref) |
| `payments.refunds` | refunds per attempt (`seq`, provider refund id, status, origin owletly/provider/manual, external ref, reason — card numbers redacted; `sending_since`: the claim of a provider call under way or ended unrecorded, BUG-1002) | RLS; one `pending` per attempt |
| `payments.webhook_events` | every received event: provider, event id, type, verified, account, object ref, attempt, **SHA-256 digest of the body** (no raw payload, no PII), status, error, process count | RLS; **global** unique (provider, event_id) = dedupe |
| `payments.settlements` + `settlement_lines` | payouts with gross/fees/net and their balance lines (linked to attempts) | RLS; unique (tenant, provider, payout id) |
| `payments.disputes` | chargebacks (open/won/lost/closed, provider status, reason, amount) | RLS; unique (tenant, provider, dispute id) |
| `payments.ipn_subscriptions` | (2026-12-19, review of BUG-0501) the bKash IPN's AWS SNS subscription confirmations of the workspace's listener: topic, SNS confirmation URL, message id, SNS timestamp (`sent_at`), status pending / confirmed / failed, error, `confirmed_at`. A signed confirmation for a topic the workspace has not saved is held here and confirmed when the merchant saves that topic (§16) | RLS; unique (tenant, provider, topic); FK to platform.tenants; at most 5 unconfirmed rows per workspace (the oldest are deleted) |
| `payments.provider_overrides` | (2026-12-18, BUG-0481) the operator's override of the workspace's payment providers: the providers it keeps (`text[]`, possibly empty), the reason (3–500 characters), who set it (`set_by`), `created_at` / `updated_at` (the latter is its "set at"), `version` (optimistic lock: a change or a clear applies only to the version it read, else 409 `retry`; §15) | RLS; one row per workspace (unique tenant_id, FK to platform.tenants); none by default; clearing deletes the row (the audit log keeps the history) |

Migrations: `0001_schema.sql` (schema), `0002_core.sql` (tables above, RLS, SECURITY DEFINER helpers
`payments.route_attempt`, `payments.route_account` — webhook routing by provider id, `payments.due_tenants` —
periodic sweeps, `payments.health_counts` — counts only), `0003_nagad.sql` (2026-12-02: `provider_accounts.provider`
may be `nagad`), `0004_nagad_first_class.sql` (2026-12-02: refund origin `manual`; backfill — a Bangladeshi
workspace whose explicit `providers_enabled` contains bkash gets nagad added, re-runnable as
`SELECT payments.backfill_nagad_enabled();`), `0005`–`0007` (see their headers), `0008_provider_overrides.sql` (2026-12-18, BUG-0481: `payments.provider_overrides`), `0009_refund_sending.sql` (2026-12-18, BUG-1002: `refunds.sending_since`, the claim of a refund's provider call), `0010_amount_mismatch_review.sql` (2026-12-19, BUG-1006: `payments.due_tenants` skips attempts held for review, `payments.health_counts` gains `review_attempts`; no table change), `0011_bkash_api_and_ipn.sql` (2026-12-19, review of BUG-0501: `attempts.provider_api`, `payments.ipn_subscriptions`). No customer name/phone/email is stored: payer details go to the provider (prefill) and nowhere else.

## 5. API

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /v1/payments/providers` | read | providers with availability, enablement, readiness, reason, mode, capabilities, account; `simulated` |
| `POST /v1/payments/providers/{bkash\|stripe}/enable` · `/disable` | manage | writes `providers_enabled` (tenant layer) validated against the pack; syncs `provider_accounts`; audit |
| `POST /v1/payments/providers/stripe/connect` | manage | creates/reuses the merchant's **own full Stripe account** (Standard controller properties, D-587) with the **platform** key, returns `onboarding_url` (Stripe-hosted account link `account_onboarding`, or the TEST page), `relationship` and, when an account was replaced (a refused, not merchant-owned one; or one recorded in the other environment — a Stripe account while payments are simulated, a simulated one with Stripe; audit reason `account_other_environment`, BUG-0493; or one recorded in Stripe's other mode, test or live, that Stripe answers 404 or 403 for under the current key, BUG-1005), `replaced_account_id`; 503 `account_not_merchant_owned` if Stripe ever answered with another configuration (nothing stored) |
| `POST /v1/payments/providers/stripe/link` | manage | (2026-12-07, founders' C-15 option 2, D-1093) link the merchant's **existing** Stripe account: Stripe Connect OAuth authorise URL (`scope=read_write`, a signed state binding the workspace for 30 minutes, redirect `<return_base_url>/public/v1/payments/stripe/oauth`, client id `stripe.connect_client_id`); in simulator mode approved at once with a TEST Standard account. 503 `stripe_link_disabled` (flag `payments.stripe.link_existing`) / `stripe_connect_client_missing` |
| `GET /v1/payments/providers/stripe/status` | read | pulls the connected account from Stripe (charges / details / requirements and the controller properties: a non-merchant-owned account is refused, `reconnect_required`); 409 `account_other_environment` (last_error too, and the rail's reason `reconnect_required`) for an account recorded in the other environment — a simulated one while payments run on Stripe, or a Stripe one while they are simulated — which neither side knows: nothing is asked, Connect Stripe replaces it (BUG-0493). Also for an account recorded in Stripe's other mode (test vs live, after ops switched the platform keys) that Stripe answers 404 `resource_missing` or 403 `account_invalid` for under the current key: an account Connect Stripe created through the API exists only in the mode of its key. One Stripe knows in both modes (OAuth-linked Standard) is pulled as usual and its row relabelled to the current mode (BUG-1005) |
| `DELETE /v1/payments/providers/stripe/connect` | manage | stops using the account (it stays the merchant's at Stripe) |
| `GET /v1/payments/settings` · `PUT` | read · manage | masked view (secrets `••••••••1234`, platform account as presence only); partial update, masked placeholders keep stored secrets, null drops an override; 403 `setting_operator_only` / `setting_global_only`. Since 2026-12-18 the view carries `override` {active, providers, withheld, reason, set_at} — the operator's provider override (§15; never who set it) — and `pack` is already narrowed by it; a `providers_enabled` round trip may keep a provider the override withholds |
| `GET /v1/payments/attempts?status=&provider=&purpose=&ref_type=&ref_id=&from=&to=` | read | cursor page |
| `POST /v1/payments/attempts` | manage | payment link for a **sales order**: amount = order total − paid online (client `amount` only cross-checked → 422 `amount_mismatch`; 422 `nothing_due`). Bangladesh (`prepay_rule.go`, BUG-1085 / BUG-1100): an order with a pre-order line → 422 `prepayment_not_for_pre_order` (checkout's code), the merchant's goods not ready to ship (shield's `advance_fee_goods_ready_to_ship` off, read as checkout reads it) → 422 `prepayment_not_for_goods_not_ready`; DCOG 2021 ৩.২.১০ allows at most 10 % in advance for them |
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
`payments.provider.linked` (with any account it replaced). The linked account's `connected_at` is the link time when it
replaces the simulator-mode placeholder or another account; re-linking the same account keeps its date (BUG-1007: the
placeholder's date, when the rail was enabled, carried over) [`TestLinkExistingStripeAccountInSimulatorMode`]. `POST /sim/{token}/complete {outcome: approve|decline|cancel}` — the simulator TEST page API used by
`apps/checkout` (`/pay/sim/:token`) for **every** simulator session (payments, billing, Connect onboarding, and since
2026-12-03 billing's renewal confirmations — kind `invoice`, outcomes approve / cancel; since 2026-12-12 billing's customer
portal — kind `portal`, no outcomes, `redirect_url` back to the console from the signed token, BUG-0492);
**404 outside simulator mode** and for forged tokens. A portal link (1 hour) or an onboarding link (5 minutes) past its
expiry answers `status: expired` (it stayed usable forever until 2026-12-18, BUG-0999): the portal keeps its way back,
an onboarding link offers no outcome and its `redirect_url` is the refresh URL (`connect_return_url?stripe=refresh`, a new
link), and approving it onboards nothing. The return token is `base64url(v1 | attempt | tenant ⊕
mask | HMAC)` derived from `OWLETLY_LINK_SECRET` (never stored); it and the Stripe link state are verified with
`OWLETLY_LINK_SECRET`, then each `OWLETLY_LINK_SECRET_PREVIOUS`, so a rotation keeps them working (BUG-0479).

Hooks (`/hooks/payments`): `POST /stripe` — the Connect endpoint of the team's platform account:
`Stripe-Signature` verified with `OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET` **before parsing** (5-minute tolerance, rotation
via comma-separated secrets), tenant from the event's `account` only (`route_account`), 404 in simulator mode.
`POST|GET /bkash` — unsigned callbacks/notifications: routed by paymentID (`route_attempt`), always a hint →
execute/query. `POST /bkash/ipn/{workspace}` — bKash's Instant Payment Notification (AWS SNS) for one workspace
(2026-12-18, §16): the SNS signature and the workspace's `credentials.bkash.ipn_topic_arn` are verified **before
parsing** (401), the subscription confirmation is confirmed, a completed payment is routed by its
`merchantInvoiceNumber` (the attempt id) and pulled; 404 without a topic and in simulator mode. `POST /simulator` — simulator webhooks signed with a key derived from `OWLETLY_LINK_SECRET`; 404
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
| `contracts.Payments` | provides | `ListProviders`, `CreatePayment`, `GetAttempt`, `Refund`, `AttemptsFor` (added), `CancelAttempt` (added), `GetRefund` (added 2026-12-12: a refund's current state, with `PaymentRefund.failure_code` (additive), so shield can follow a refund answered as pending — only a success is published; BUG-0503) — for checkout (prepaid orders), sales (refunds), shield (advance fees since 2026-12-02: purpose `advance_fee`, ref `sales.order`; shield follows `payments.payment.*` of the attempts it created). Mutating methods refuse while the module is killed (D-064). Optional extension `contracts.PaymentProviderOverrides` (2026-12-18, BUG-0481): `ProviderOverride` — the operator's override of the workspace's providers and the providers an override may keep (`allowed`), read by the ops tenant page (`payment_provider_override` of `GET /ops/v1/integrations?tenant_id=`); reason `contracts.PaymentReasonOperatorOverride` (`operator_override`) is additive |
| `contracts.Workspace` | consumes (identity) | profile + pack on every rail decision; owners' e-mail for Connect |
| `contracts.Orders` | consumes lazily (sales) | amount validation for `sales.order` refs; payment links; seeder |
| `contracts.Contacts` | consumes lazily (crm) | seeder only (find the demo prepaid orders) |
| `payment.bkash` | uses | merchant's own credentials (tenant settings); confirm-required (execute after approval), no settlements API, unsigned callbacks. API v1.2.0-beta (default): no void, no auth-capture. API v2 (`credentials.bkash.api_version`, §16): Auth & Capture (partial, once) and Void of a hold, Refund Status, the signed IPN |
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
| `return_base_url` | setting, operator-only | "" = owletly-core's public API origin (`OWLETLY_PUBLIC_API_URL`, required in production since 2026-12-28; dev `http://localhost:<port>`; BUG-0464, 2026-12-12) | public base URL of owletly-core for the return endpoint, the Stripe OAuth redirect and the SSLCommerz IPN | must be owletly-core's public URL; an operator's value wins |
| `connect_return_url` | setting, operator-only | "" = `<console>/payments/providers`, the console being `OWLETLY_CONSOLE_URL` (else derived: `app.<domain>` of `OWLETLY_PUBLIC_BASE_URL`; dev `http://localhost:5173`; 2026-12-28) | where merchants land after Stripe onboarding | a merchant echoing the shown value writes nothing (never pinned in the tenant layer) |
| `credentials.bkash.*` | setting (secrets masked) | — | merchant's bKash credentials; `base_url` operator-only; `mode` test/live; `api_version` **operator-only** (v1.2.0-beta default, v2 a preview until its sandbox run; it applies to new payments, each attempt keeps its own, §16); `ipn_topic_arn` the merchant's IPN topic (an SNS topic ARN; empty = IPN off); the view adds `ipn_url` and `ipn_subscription` (§16) | live needs `payments.live_mode` |
| `credentials.nagad.*` | setting (private key masked) | — | merchant's Nagad credentials (2026-12-02); `base_url` operator-only (mirrors bKash's R11 rule) | live needs `payments.live_mode` |
| `credentials.sslcommerz.*` | setting (`store_passwd` masked) | `channels: auto`, `mode: test` | the merchant's own SSLCommerz store (2026-12-03); writes refused (422 `provider_unavailable`, reason `contingency_off`) while the contingency is off; `base_url` operator-only; `channels` auto = cards only while Owletly's direct bKash can take payments for the workspace, every store channel (cards and wallets) once bKash is off (Nagad never counts: not a shopper rail, D-1120) | live needs `payments.live_mode` and counsel |
| `payments.bd_card_contingency` | flag (global/tenant) | **false** | on → Bangladeshi workspaces are offered `sslcommerz` (method `card`) in `ListProviders`, settings, checkout and the advance-fee page; off → listed unavailable with reason `contingency_off` (Bangladesh only; other countries never see it); started attempts and their refunds always finish | switch on only when bKash or Nagad rejects Owletly (runbook) |
| `stripe.*` | setting, **global layer only** | `mode: test` | team's platform Stripe account (held by Lumetrix); tenant overrides are ignored | live needs `payments.live_mode` |
| `payments.provider.<name>.enabled` | flag (global/tenant) | true (bkash, nagad, stripe, sslcommerz) | off → new payments 503 `provider_disabled`; webhooks, pulls and refunds continue; the other wallet keeps working | — |
| `payments.refunds` | flag | true | off → refunds 503 `refunds_disabled` | — |
| `payments.live_mode` | flag | **false** | allows live credentials (sk_live_, bKash live) | turn on only after the ADR-0021 counsel items and the rail's sandbox run — and after `payments.open_live_rail` records that run: the live gates (`module.LiveGater`, `gates.go`; `owletly alpha status`) report one gate per rail (`payments.live_rail.<provider>`: the flag on anywhere with no recorded run blocks), the platform Stripe keys, their mode and the Connect endpoint secret (`payments.stripe_keys` / `_mode` / `_connect_secret`) and `payments.no_simulated_accounts`. The record lives in `platform.module_settings` under `payments.live_rails` (global; `status.go`), never in the settings editors; `payments.close_live_rail` withdraws it. 2026-12-22, beta plan A5 |
| actions | — | — | see §2; all idempotent (pulls, original idempotency keys) | — |

## 9. Operations (runbook)

| Question | Answer |
|---|---|
| Healthy? | `GET /ops/v1/modules` → payments health: `integrations_mode`, `platform_stripe_configured`, `platform_stripe_mode`, `live_mode_allowed`, `providers_killed`, counts (`open_attempts`, `overdue_attempts`, `review_attempts`, `pending_refunds`, `failed_webhooks`, `open_disputes`); degraded when attempts are overdue > 15 min, attempts are held for review (`review_attempts`: open attempts whose provider record says money was taken for another amount or currency, or without its amount, `failure_code amount_mismatch`, not counted as overdue; BUG-1006; until a matching record, a full refund at the provider or `payments.resolve_review` ends the hold), or webhooks failed, or (production, BUG-0464) when `return_base_url` or `connect_return_url` still points at localhost (`unreachable_urls`), or when `connect_return_url` is on another origin than `OWLETLY_CONSOLE_URL` (`stale_console_urls`, 2026-12-28: a value set by hand before the console moved). Metrics in §2. |
| Shopper paid but the order still waits | `GET /v1/payments/attempts/{id}` (webhook trail) → `POST …/sync`; or action `payments.reconcile_provider {provider}`. Missing Stripe webhooks: check the Connect endpoint secret (`OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET` in the server `.env`; the `payments.stripe_connect_secret` gate and `GET /ops/v1/credentials` show its presence) and `payments_webhooks_total{result="rejected"}`. |
| bKash shows paid, Owletly expired | by design bKash payments are executed only while the attempt is open; an approved-but-unexecuted bKash payment is not taken. A `late_capture` row means money moved after closure: refund or reconcile with the order. |
| Kill switches | module kill (D-059/D-064): routes 503, hooks 503 (providers retry), jobs skip the tenant, port mutations refuse; provider flag: only new payments stop. A suspended workspace or a disabled payments module does not stop hooks (BUG-0472): the workspace's API and shopper pages are refused, its providers' events are still recorded. |
| Stripe shows `reconnect_required` | the connected account is not the merchant's own full Stripe account (a pre-2026-12-03 Express test account; audit `payments.provider.account_refused`): Owletly never charges on it. The merchant clicks **connect** again → a new Standard-equivalent account (audit `payments.provider.account_replaced`); close the old test account in Stripe. Runbook §4. The same reason with `last_error = account_other_environment`: the account was recorded in the other environment (simulated vs Stripe, BUG-0493); **connect** again replaces it (audit reason `account_other_environment`). |
| Replay / repair | `payments.replay_webhook {event_id}` re-pulls the event's object (raw bodies are never stored); `payments.expire_attempts` (an attempt the provider no longer knows — never created there, purged, or a simulator restarted without `OWLETLY_SIM_STATE_DIR` (with it the simulator keeps its attempts and refunds across restarts, BUG-0861, and drops a session 30 days after it is over or 180 days after its last change while it holds money, and voids an authorisation not captured within 7 days, BUG-0995) — is closed: nothing can be captured on it; an outage keeps it open); `payments.sync_settlements {since}`; `payments.sync_connect_account`. |
| Jobs | `payments.expire_attempts` every 1 min · `payments.reconcile_pending` every 5 min (open attempts not synced for 2 min, pending refunds re-sent with their original keys — never one whose provider call is under way, and a bKash refund whose call ended without its answer recorded goes to the merchant instead, BUG-1002) — both skip an attempt held for review (`failure_code amount_mismatch`, BUG-1006; migration `0010_amount_mismatch_review`: `payments.due_tenants` and `payments.health_counts`): ops' `payments.reconcile_provider` still pulls it and counts it as `needs_review`, a disagreeing record that took no money as `mismatched` (not held: the attempt expires as usual), and one refunded in full as `changed` (the attempt closes as failed); the ops action `payments.resolve_review` closes a held one after review (refunds and voids nothing) · `payments.sync_settlements` every 6 h · `payments.refresh_connect` every 1 h (in simulator mode a connected account the simulator lost — a restart without `OWLETLY_SIM_STATE_DIR`, an emptied directory — is first restored from the workspace's row, so it does not fail with `not_found`; an account recorded in the other environment is skipped without a warning, its row says `account_other_environment`; BUG-0493) · `payments.process_webhook` (retry of a webhook whose pull failed; 10 attempts). Tenants come from `payments.due_tenants`. |
| bKash or Nagad rejects Owletly | runbooks/payments.md "If bKash or Nagad rejects us — the card contingency": kill the rejected wallet, switch `payments.bd_card_contingency` on, merchants connect their own SSLCommerz store and enable it; health shows `bd_card_contingency`. |
| Go live on a rail | close the ADR-0021 counsel items + sandbox run recorded in `kb/logbook/sandbox-runs.md`, then `payments.open_live_rail {provider, sandbox_run: "<the run's heading>"}` and check `owletly alpha status` (Stripe: confirm in test mode that `POST /v1/accounts` with the Standard controller properties returns `type=standard`, and that Lumetrix's platform profile is "SaaS, Stripe handles pricing"), set the platform keys (global layer), register the Connect webhook endpoint `https://<core>/hooks/payments/stripe` (events: checkout.session.*, payment_intent.*, charge.refunded, charge.dispute.*, account.updated, payout.paid) with the pinned API version, then flip `payments.live_mode`. |

## 10. Security and privacy

* **No card data** (SAQ A): hosted pages only; only brand/last4/expiry stored. Card-like numbers (13–19 digits,
  Luhn) are redacted from every free-text field before storage or provider calls, rejected in settings and in any
  path/query, and the module logger redacts them from every record (`cardsafe.go`) [`TestCardNumbersAreNeverLogged`].
  The scan is the platform's linear one (`httpx.CardSpans`): the path/query refusal runs before authentication on every
  payments route, so a long `1+1+1…` query costs no more than reading it (BUG-1035: the module's own first scan was
  cubic in the digit groups, seconds of CPU per 4 KiB) [`TestRefuseCardPathsIsLinear`, `TestCardSpansMatchesTheExhaustiveSearch`].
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
| SSLCommerz and Stripe: a 2xx whose body did not arrive whole (cut off part way, even when what arrived decodes; or empty) was read as an answer: a Stripe refund cut off after its `succeeded` was taken as made, an SSLCommerz refund cut off after a `failed` as refused (recorded failed, which invited a second refund). Since 2026-12-27 (compaction F6, BUG-1567) both adapters read it as an outage (`ikit.Response.Unreadable`): Stripe's is retryable (every call that moves money carries its idempotency key, so the reconcile job's retry is answered from the key); SSLCommerz's refund is a pending refund with failure code `provider_outcome_unknown`, handed to the merchant at once as bKash's is (a retry would answer without the reference the status query needs), and its reads are retryable | merchant confirms by hand (SSLCommerz) | payments | BUG-1567 (`TestSSLCommerzRefundWhoseAnswerCannotBeReadIsNeverSentAgain`; golden `payment-stripe`, `payment-sslcommerz`) |
| bKash: its refund call takes no idempotency key (up to 10 partial refunds per payment), so a refund call whose answer was lost after it reached bKash (a timeout or a connection dropped after it was sent, a 5xx, an unreadable answer — garbled, cut off before or part way through its body, or empty, since 2026-12-27 for the last three (compaction F5: v1.2.0-beta read them as a failed refund) — or the caller giving up meanwhile) may have been executed. Until 2026-12-18 it stayed pending and the reconcile job sent it again (BUG-1002: a second refund). Now the wallet client answers it as `refund_outcome_unknown` and the adapter as a pending refund with failure code `provider_outcome_unknown`: a pending **manual** refund at once (audit `payments.refund.manual_required`, reason `provider_outcome_unknown`), never re-sent; the merchant looks in the bKash panel and confirms it with bKash's refund transaction id, or withdraws it when bKash shows none. A refund call that never reached bKash (connection refused, DNS, TLS, a 429, a caller that gave up before it was sent) stays retryable. The provider's answer is recorded on a context the caller cannot cancel, so the hand-off survives a caller that gave up. A refund is claimed before its call (`sending_since`, invariant 5): the ops action never sends a refund still in flight, and a bKash refund whose answer bKash gave but Owletly could not record (a failed write, the process killed) goes to the merchant once its claim is 5 minutes old, never back to bKash. Shield's deprecated wallet rail calls the wallet client directly: it shows `refund_outcome_unknown` (503) and releases its claim | merchant confirms by hand | payments | BUG-1002 (`TestBkashRefundWhoseAnswerWasLostIsNeverSentAgain`, `TestBkashRefundWhoseCallerGaveUpIsNeverSentAgain`, `TestBkashRefundAnsweredButNotRecordedIsNeverSentAgain`, `TestBkashRefundInFlightIsNotSentAgainByTheOpsReconcile`, `TestBkashRefundAnswerLostIsHandedOver`, `TestCallTellsWhetherTheRequestMayHaveBeenSent`; F5: `TestBkashRefundWhoseAnswerCannotBeReadIsNeverSentAgain`, wallet `TestAnswerThatCannotBeReadIsNeverAnOutcome`) |
| SSLCommerz: changing a workspace's `store_id` while card attempts are open — the pull then asks the NEW store, so a payment made at the old store is never seen (no false capture: a `tran_id` is unique per attempt) | rare lost late capture; check the old store's panel | payments | review 2026-12-03 |

## 13. Change history

| Date | Change | PR / ADR |
|---|---|---|
| 2026-12-01 | Module built: rails by pack, bKash + Stripe Connect, simulator TEST page API, webhooks, refunds, disputes, settlements, jobs, actions, seed | ADR-0021 |
| 2026-12-22 | D-1676 / CRED-2: the Lumetrix Stripe account comes from the server environment only (`OWLETLY_STRIPE_SECRET_KEY`, `_PUBLISHABLE_KEY`, `_CONNECT_WEBHOOK_SECRET`, through the integrations hub; `applyPlatformStripe` fills the keys, the mode follows the key; the `stripe.secret_key` / `publishable_key` / `connect_webhook_secret` / `mode` settings were removed — 400 `validation_failed` on any layer — and migration 0012 cleared the stored values; the ops action `payments.seal_credentials` went with them, the job of that name still seals merchants' credentials); `StripePlatform.Missing()` names the variable Flow B still lacks (health `platform_stripe_missing`, settings view `platform.stripe_missing`, `platform_not_configured` error text); the hub injects `payment.stripe` `secret_key` for live adapters built without one. Merchant bKash / Nagad / SSLCommerz credentials stay per workspace in the vault (D-587) | `TestApplyPlatformStripe`, [security.md](../security.md) §7 |
| 2026-12-02 | shield's advance fee collected through `contracts.Payments` (ADR-0021 step 4); `payment.nagad` adapter (wraps the wallet Nagad client), `credentials.nagad`, migration 0003; Nagad simulator mimics Nagad (no execute, no refunds) | ADR-0021, shield.md §3.1 |
| 2026-12-03 | **Bangladesh card contingency, dormant** (D-585 / D-586): `payment.sslcommerz` adapter + simulator, flag `payments.bd_card_contingency` (default off), `credentials.sslcommerz`, reason `contingency_off`, IPN hook `/hooks/payments/sslcommerz`, POST return, refund-status polling (`payment.RefundQuerier`), migration 0005 (provider_accounts constraint) | D-585, D-586, D-587 |
| 2026-12-04 | **Provider credentials sealed at rest** (D-745 extended): merchant bKash / Nagad / SSLCommerz secrets and the platform Stripe keys are stored sealed by `platform/vault` inside the settings documents (`payments:<setting path>`, bound to the workspace; `uuid.Nil` for the global layer); `UpdateSettings` seals before storing (write-only API unchanged), reads open them; the data migration of existing plaintext values is the sweep `SealStoredCredentials` (worker start, job `payments.seal_credentials` every 10 minutes for ops-editor writes, action `payments.seal_credentials`), which also re-wraps values sealed with an old vault key. `store_passwd` schema max length 1024 (sealed form; plaintext still ≤ 30) | Owletly connect run 2, [runbooks/connect.md](../../runbooks/connect.md) §11 |
| 2026-12-05 | Reliability review: provider secrets may be up to **4096 characters as typed** (a 4096-bit Nagad RSA key in PEM is about 3,300) — the schema limit is the sealed form's (`vault.SealedLen(4096)`) and the plaintext limit is checked before sealing (400, field `credentials.<provider>.<key>` `too_long`, "got N" = the length typed); before, a 3,272-character key failed the 4,096 limit once sealed. The sealing sweep (`payments.seal_credentials`, `connect.rewrap_secrets`) goes on past a workspace whose layer cannot be sealed: logged, counted (`SealResult.failed`) and returned joined at the end (before, one bad layer stopped the sweep for every workspace after it, so an old vault key could never be retired) | `TestLongSecretsAndSweepPastFailures` |
| 2026-12-03 | Review of the card contingency: the SSLCommerz adapter refuses the sandbox host in live mode and the live host in test mode whatever the case, port or path of an operator's `base_url`; a refund accepted without `refund_ref_id` (`payment.RefundReferenceLost`) becomes a pending manual refund instead of being re-sent forever | review 2026-12-03 |
| 2026-12-03 | **Stripe Connect on the merchant's own full Stripe account** (D-587, BUG-0565 / BUG-0566): accounts created with the Standard controller properties instead of `type=express`; non-merchant-owned accounts refused for charges (reason `reconnect_required`) and replaced on the next connect; `payment.PaymentRequest` loses its application-fee field, `platform_fee_bps` capped at 0; providers and connect results carry `relationship`; simulator accounts are Standard-equivalent; TEST page kind `invoice` for billing's 3-D Secure renewals. No migration (nothing live) | D-587 |
| 2026-12-02 | Founders' decision: **Nagad first-class** next to bKash in Bangladesh — enabled by default (pack `ProvidersEnabledByDefault`, flag default on), manual refunds (origin `manual`, confirm / cancel endpoints, `refund_mode`), migration 0004 (backfill) | founders 2026-12-02 (supersedes the "off by default" decision point) |
| 2026-12-07 | **Nagad is Owletly's own subscription rail only** (founders, 2026-12-07: "Nagad only for our subscriptions"): the Bangladesh pack offers shoppers bKash (and cash on delivery at checkout; cards only under the dormant contingency); Nagad is no longer listed, enableable (`/providers/nagad/*` 404) or payable, its kill flag is gone; migration `0006_nagad_subscriptions_only.sql` (`payments.remove_nagad_from_checkout()`) removed it from every stored `providers_enabled`. The adapter stays (billing collects Owletly's invoices by Nagad); a Nagad attempt or manual refund started before still finishes. Tests: `TestNagadIsNotAShopperRail`, `TestRailsFollowTheCountryPack` | founders 2026-12-07, [alpha runbook](../../runbooks/alpha.md) §8 |
| 2026-12-22 | BUG-1085 / BUG-1100: `POST /v1/payments/attempts` applies the country's ready-to-ship rule before opening an order prepayment (`prepay_rule.go`): in Bangladesh an order with a pre-order line is refused with checkout's 422 `prepayment_not_for_pre_order`, and while shield's `advance_fee_goods_ready_to_ship` is off with 422 `prepayment_not_for_goods_not_ready` (DCOG 2021 ৩.২.১০; D-541, D-1472); the attestation is read as checkout reads it (shield not installed = ready; unreadable = 503 `settings_unavailable`). Tests: `TestBUG1085OrderPrepaymentRefusedForAPreOrderInBangladesh`, `TestBUG1100OrderPrepaymentRefusedWhileGoodsAreNotReadyToShip` | BUG-1085, BUG-1100 |
| 2026-12-23 | Review of beta batch LIVE-2: `channels: auto` of the SSLCommerz store follows Owletly's direct **bKash alone** (`sslChannels` no longer consults a Nagad rail state — unreachable since 2026-12-07, the Bangladesh pack never offers `nagad`, D-1120; the settings schema already said so, the Go comments, §8 row, runbook §3.2 step 4 and §7.1 now agree); the sandbox-run heading an operator names in `payments.open_live_rail` may be dated up to one day past the UTC date (`sandboxRunDateSlack`: the heading carries the operator's local date, so a Dhaka or Sydney run of today opens its rail before 06:00 / 11:00 local), later dates stay refused. Tests: `TestSSLCommerzAutoChannelsFollowBkashOnly`, `TestParseSandboxRun` | review of LIVE-2, D-1120, [runbook §9](../../runbooks/payments.md) |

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
  (`OWLETLY_PUBLIC_API_URL` / `OWLETLY_PUBLIC_BASE_URL`, config `APIBaseURL` and `ConsoleBaseURL`; since 2026-12-28
  `OWLETLY_PUBLIC_API_URL` is required in production and the console is `OWLETLY_CONSOLE_URL`) instead of localhost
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
  hourly refresh skips it instead of warning every hour. BUG-1005: Stripe's own test and live modes are told apart by
  Stripe's answer, since the row cannot tell an account Connect Stripe created with the test key (it exists only in test
  mode) from an OAuth-linked one (one id in both): after a switch of the platform keys, a status pull that Stripe answers
  404 or 403 for is refused the same way (409 `account_other_environment`, `last_error`, `reconnect_required`, the job
  skips it), and Connect Stripe asks Stripe first and replaces such an account with one made under the current key
  instead of asking for an account link of it (`TestStripeTestModeAccountAfterTheSwitchToLive`).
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
* 2026-12-18 — BUG-0481: the **operator provider override** (ADR-0021 §3 "ops can override per tenant", built as the
  founders' default of 2026-12-18 for their review; §15): table `payments.provider_overrides` (migration 0008), actions
  `payments.set_provider_override` / `payments.clear_provider_override` (a reason each), reason `operator_override`,
  `countrypack.Pack.WithProviderOverride`, the optional port extension `contracts.PaymentProviderOverrides`, the
  settings view's `override`; ops tenant page (Payment providers → Operator override) and console (Payments →
  Providers notice). Tests `override_test.go`, `TestProviderOverrideOnlyNarrowsThePack`,
  `TestOpsIntegrationsShowThePaymentProviderOverride`, `PaymentProvidersCard.test.tsx`, console `pages.test.tsx`.
  Review repairs the same day: Stripe connect, link and the link's return follow the override (they read the raw
  country pack); enable / disable and the settings view start from the merchant's own enablement before the override
  (an enable under a "cards only" override wrote a list without the default bKash, so clearing it did not give bKash
  back); the table has `created_at` / `updated_at` and uses `version` as an optimistic lock (data-model C5 / C11).
  Tests `TestClearingAnOverrideRestoresTheMerchantsDefaultEnablement`, `TestStripeOnboardingFollowsTheOverride`,
  `TestProviderOverrideWritesAreOptimisticallyLocked`; the console's `?stripe=link&result=unavailable` text.
* 2026-12-18 — BUG-1003 (console, Payments → Providers): the Stripe card says the connected account's `last_error` in
  words (`accountErrorText` in `modules/payments/lib/labels.ts`), never the code. `account_other_environment` and
  `account_not_merchant_owned` say to connect Stripe again, which replaces them (BUG-1004). `not_found` (Stripe
  answers 404 for the account) says to contact Owletly support, and the card offers no setup button for it: Connect
  Stripe reuses a same-mode account, so its onboarding link would fail with `not_found` again. A status pull or a
  connect that Stripe answers 404 for the stored account toasts the same sentence and reloads the card (ConnectStripe
  has already recorded the account as connecting again when Stripe refuses its onboarding link). Any other code reads
  "Owletly could not check this account with Stripe…". Runbook §11 says what support does.
* 2026-12-18 — BUG-0501: **bKash API v2** behind the platform setting `credentials.bkash.api_version` (built as the
  founders' backlog default of 2026-12-18 for their review; §16): the wallet client `wallet/bkash_v2.go`, the adapter's
  v2 path (Auth & Capture, Void, Refund Status for lost refund answers), the IPN listener (`sns.go`, `POST
  /hooks/payments/bkash/ipn/{workspace}`), the simulator's `BkashV2` view; the approval capture is `ConfirmOnly`;
  `closeOpen` pulls first on confirm-required providers. Tests `bkash_v2_test.go` (wallet, payment, module),
  `sns_test.go`, `simulator_bkash_v2_test.go`, `bkash_v2_hub_test.go`, console `credentials.test.ts`.
* 2026-12-19 — BUG-0501 review (§16): each attempt records the API it was made on (`attempts.provider_api`, migration
  0011) and is always operated through it, so an operator's switch applies to new payments only; billing's bKash
  `api_version` is removed (billing stays on v1.2.0-beta); a merchant can no longer drop the workspace's own
  `api_version` (null), and a round trip of today's value is not written; an IPN subscription confirmation that comes
  before its topic is saved is held (`payments.ipn_subscriptions`) and confirmed when the merchant saves the topic, and
  the settings view shows the subscription's state; a lost v2 refund is looked up only when Refund Status was read before
  it; `maxRefundableAmount` caps refunds; an SNS certificate URL the SNS host does not have is a 401 (not 503). Tests
  `bkash_v2_review_test.go` (module), `bkash_v2_test.go` and `sns_test.go` (payment), console `credentials.test.ts`.
  Later the same day: the payer's return reads `?paymentId=` as well as the documented `?paymentID=` (as the callback
  hook does), and v1.2.0-beta's `Pending Authorized` keeps a v2 payment open instead of failing it (tests
  `TestBkashV2LiveCheckoutAndIPN`, `TestBkashV2StatusMap`).

## 14. The Bangladesh card contingency (SSLCommerz, dormant)

Decisions D-585 / D-586 (founders 2026-12-03); research `kb/architecture/integrations/sslcommerz.md`; runbook
`runbooks/payments.md` "If bKash or Nagad rejects us — the card contingency".

| Aspect | Behaviour |
|---|---|
| Who is paid | the **merchant**, on SSLCommerz's hosted page under the merchant's own store and Merchant Enrollment Form; SSLCommerz settles to the merchant's own bank account. Owletly creates the session with the merchant's credentials, verifies, records and refunds on the merchant's instruction — no application fee, split or payout exists |
| Gate | country pack BD lists `sslcommerz` in `CheckoutPaymentProvidersGated` and `card` in `CheckoutMethodsGated`; payments applies `Pack.WithCheckoutContingency()` only while `payments.bd_card_contingency` is on for the workspace (global or tenant layer). Off: `ListProviders` shows `sslcommerz` unavailable with reason `contingency_off` (Bangladesh only), enable / credentials writes / payments are refused 422 `provider_unavailable`. Other packs never list it |
| On | the merchant saves `credentials.sslcommerz.{store_id, store_passwd}` and enables the provider (never enabled by default, never the default provider); checkout offers "Pay now by card (Visa / Mastercard)" with a note that the shop is paid directly; shield's advance page offers "Card (Visa / Mastercard)" next to bKash (never Nagad: not a shopper rail, D-1120). The per-provider kill flag `payments.provider.sslcommerz.enabled` stops new card payments; bKash / Nagad keep their own kill flags |
| Verification | IPN (`POST /hooks/payments/sslcommerz`, routed by `tran_id`) and browser returns (`POST /public/v1/payments/return/{token}`) are hints; capture only after the transaction query + Order Validation API with the tenant's credentials (tran_id, BDT, initiation amount = settled amount, then payments' own amount check) |
| Amounts | BDT only, 10.00 – 500,000.00 per transaction (refused before any call otherwise) |
| Refunds | API (partial allowed), `refund_trans_id` derived from the idempotency key; the refund stays `pending` until the reconcile job's status query reports `refunded` (`cancelled` = failed); then `payments.payment.refunded` |
| Books | captures to 1155 "Card & gateway clearing (SSLCommerz)"; SSLCommerz's fee (amount − `store_amount`) posted at capture to 6310 (books setting `capture_fee_providers`) |
| Switching off again | new card payments stop at once; attempts already started finish and stay refundable |
| Live money | needs `payments.live_mode` and the counsel items of D-586 (legal §8 Q14, decision report P1-16) plus the SSLCommerz questions Q-S1…Q-S7 |

## 15. The operator provider override (since 2026-12-18)

ADR-0021 §3: "A tenant can only enable providers its country pack offers; ops can override per tenant." Built on
2026-12-18 (BUG-0481) as the **founders' default**, for their review: an operator may change a workspace's payment
providers **only within the set its country pack offers now**. Code: `override.go`; runbook
[payments.md §3.4](../../runbooks/payments.md).

| Aspect | Behaviour |
|---|---|
| What it can do | keep a subset of the pack's providers (pack order, so the default is the pack's first one kept) and withhold the rest: an empty list leaves cash on delivery only; with the card contingency on, keep `bkash` only (this workspace stays out of it) or `sslcommerz` only (cards only) |
| What it can never do | add a provider the country does not offer: Stripe or cards for a Bangladeshi workspace outside the counsel-gated contingency (D-585 / D-586), bKash elsewhere, Nagad for shoppers (D-1120). `SetProviderOverride` refuses one with 422 `provider_unavailable` (reason `not_in_country_pack`, or `contingency_off` for SSLCommerz while the switch is off), an unknown name with 422 invalid; `Pack.WithProviderOverride` ignores one anyway. A stored `sslcommerz` is not offered once the contingency is off (the switch still decides) |
| Where it applies | `effectivePack` = the pack, then the contingency, then the override: rail states (`ListProviders`: a withheld provider is `available: false`, reason `operator_override`), checkout's choices, `CreatePayment` (422 `provider_unavailable`, reason `operator_override`; the default provider is the pack's first kept one), enable (refused), Stripe onboarding (`POST …/stripe/connect` and `…/stripe/link` refused the same way; a link started before the override comes back `?stripe=link&result=unavailable`, audit `payments.provider.link_refused` with the reason, and its one-time code is left unused), settings validation (a `providers_enabled` round trip may keep a withheld provider), the settings view (`pack` narrowed, `override` shown), provider account sync (a withheld wallet's row goes `disabled`, event `payments.provider.disconnected` with the reason; back to `active` on clear). A read error of the override fails the request; it is never taken as "no override" |
| What it leaves alone | payments already started on a withheld provider (webhooks, pulls, refunds finish), and a Stripe account already connected (refresh, account events, disconnect); the merchant's own `providers_enabled` (restored as it was on clear): every write of it (enable, disable, a settings form round trip) starts from the merchant's own list, or while unset from the pack's defaults **before** the override (`merchantEnabled`), and the settings view's `providers_enabled` shows that same list, so enabling SSLCommerz under a "cards only" override never drops the default bKash; the provider kill flags and the contingency switch (independent) |
| Reason and audit | a reason of 3–500 characters (no card-like number) to set and to clear; `payments.provider_override.set` (before / after: kept, withheld, allowed, reason, who, when) and `payments.provider_override.cleared` (the removed override and the reason), plus ops' action audit row; the same providers with the same reason again write nothing; two operators changing one workspace at once: the second gets 409 `retry` (optimistic lock on `version`), so each audit row's "before" is exactly what it replaced |
| Who sees it | ops: `payment_provider_override` {allowed, active, providers, withheld, reason, set_by, set_at} in `GET /ops/v1/integrations?tenant_id=` (tenant page → Payment providers → Operator override, with Override / Change / Clear); the merchant: `override` {active, providers, withheld, reason, set_at} in `GET /v1/payments/settings` (console Payments → Providers: "bKash is paused for your shop", the reason and the date; the operator is never named) |
| Default | none: no workspace has an override until an operator sets one |

## 16. bKash API v2 and the Instant Payment Notification (since 2026-12-18, a preview)

Built on 2026-12-18 as the founders' backlog default (BUG-0501) from bKash's **public** v2 documentation
(developer.bka.sh, pages dated 2026-09-29 and 2026-10-06), **without a sandbox run**. v1.2.0-beta stays the default
until the run in [accounts-and-secrets](../../runbooks/accounts-and-secrets.md) §4.9.1 has passed
(`payment.BkashV2Validated`, false today; the settings view's `credentials.bkash.api_validated`).

| Part | What it does |
|---|---|
| Selection | `credentials.bkash.api_version` = `v1.2.0-beta` (default, also "") or `v2`: an **operator-only** setting (global layer = the platform, or a workspace override the operator sets). A merchant's write of another value is 403 `setting_operator_only`, and so is dropping the workspace's own value (null for the key, for `credentials.bkash` or for `credentials`: 2026-12-19); sending today's value back is no change and is not written. The setting applies to **new payments**: each attempt records the API it was made on (`attempts.provider_api`) and is always queried, executed, captured, voided and refunded through it (`clientForAttempt`), in live and simulator mode alike, so a switch in either direction never sends a v1.2.0-beta paymentID to v2 (2026-12-19). An endpoint override (`base_url`, operator-only) written for one API serves the other's payments on the same host (`payment.BkashBaseURLFor`: `…/v1.2.0-beta` ↔ `…/v2/tokenized-checkout`). In simulator mode the setting selects the bkash simulator's `BkashV2` view (`integrations.Hub.Payment`), live the v2 client. **Billing** (Owletly's own invoices) has no such setting: it stays on v1.2.0-beta, because it does not record each payment's API and only sells (2026-12-19) |
| v2 client | `wallet/bkash_v2.go`: base `https://tokenized.sandbox.bka.sh/v2/tokenized-checkout` (production assumed `tokenized.pay.bka.sh/v2/…`); grant / refresh token (at most two token calls an hour: one id_token per credential set per process, refreshed 5 minutes before it expires, a grant only when the refresh is refused); create (`intent` sale or authorization), execute, query, refund, Refund Status; the v2 error envelope (`externalCode` / `errorMessageEn`) |
| Capabilities | v2 adds `AuthCapture` and `Void`; still `ConfirmRequired` (execute after the payer's approval), refunds still without an idempotency key (`RefundIdempotent` false, BUG-1002), `SignedWebhooks` false (the redirect callback is unsigned; the IPN is signed but names no paymentID, so it is still pulled, D-057) |
| Capture | one step per call, from bKash's own record (the query): approved and not executed → execute (a sale is captured; an authorisation becomes a hold); not approved yet (`verificationStatus` Incomplete) → nothing is executed (bKash executes a paymentId once); a hold → captured all or in part, once, unless `ConfirmOnly`. Owners' approval paths (the callback hint and the payer's return; billing's invoice verification) send `ConfirmOnly`, so an approval never takes a hold; the reconcile job only pulls. When bKash's answer or query does not say how much a capture took (`capturedAmount`, UNCONFIRMED), the capture's answer reports what was asked and a later query of the captured authorisation reports nothing captured, so payments never raises a partial capture to the whole hold (a partial capture whose own answer was lost is recorded as the full amount until the sandbox run says what the query reports) |
| Void | a hold is released; a payment never executed cannot be cancelled at bKash (`invalid_state`; it lapses unexecuted, and owners never execute a closed attempt); `closeOpen` pulls first on confirm-required providers and voids only a hold |
| Lost refund answers | before a v2 refund the adapter lists the payment's refunds (Refund Status); when the refund's answer is lost it looks again: exactly one new completed refund of that amount is the refund (succeeded, with bKash's id); anything else stays `provider_outcome_unknown` for the merchant (BUG-1002). When the list before the refund could not be read, nothing is guessed: the refund goes to the merchant (2026-12-19; an earlier refund of the same amount must never pass for the lost one) |
| Refund cap | v2's `maxRefundableAmount` (the amount less a coupon's share) caps all refunds of a payment: a refund above it (counting the refunds Refund Status lists) is refused before anything is sent, `payment_rejected` saying the cap (2026-12-19) |
| IPN | `POST /hooks/payments/bkash/ipn/{workspace}` (the settings view's `credentials.bkash.ipn_url`, which the merchant gives bKash): AWS SNS signature (SignatureVersion 1 or 2, certificate only from `https://sns.<region>.amazonaws.com/…pem`, message at most 1 hour old) and the workspace's `ipn_topic_arn` verified before parsing; the subscription is confirmed by a GET of its SNS URL (SNS host, the same topic); a completed transaction routed by `merchantInvoiceNumber` (the attempt id) is pulled; other wallet transactions (QR, USSD, app) are recorded and ignored. A subscription confirmation for a topic the workspace has not saved (bKash's setup often comes before the merchant has the topic, or the saved one is mistyped) is verified the same way without the topic pin and **held** (`payments.ipn_subscriptions`, 200 `held`); it is confirmed when the merchant saves that topic (after every merchant settings write, within SNS's two days), and the settings view's `credentials.bkash.ipn_subscription` says where it stands (off / held / other_topic / awaiting_confirmation / confirmed / failed / expired; 2026-12-19). Any other message without a saved topic → 404. For checkout payments IPN never replaces the callback: bKash reports only completed transactions, and a tokenized checkout payment completes only when Owletly executes it, so IPN only shortens the wait when the answer of Owletly's own execute (or capture) is lost, which the reconcile pull also finds |
| Not built | no owner creates manual-capture payments yet: shield's hold-until-dispatch advance (the reason the bug was logged) needs the founders' P3-12 answer and the counsel's view on holds; billing on v2 (it would first have to record each payment's API) and billing's bKash IPN; the callback's `signature` parameter (v2 create returns one; its use is undocumented) |
