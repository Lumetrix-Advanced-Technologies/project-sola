# payments — online payments module (sola platform family)

> Status: Living · Owner: payments team · Created 2026-12-01 · Last reviewed 2026-12-02 (shield's advance fee; Nagad first-class next to bKash)
> Manifest: `services/core/internal/modules/payments/module.go` · Version: 0.1.0 · Tier: core
> Decision: [ADR-0021](../../adr/0021-payment-providers.md) (Accepted 2026-12-01) — Flow B. Related: ADR-0007, ADR-0008,
> ADR-0012, ADR-0014, ADR-0019, D-057 (pull-to-verify), D-059 / D-064 (kill switches), BUG-0190 (operator-only URLs).

## 1. Purpose

A shopper pays the **merchant** online — a prepaid order or an advance fee — straight into the merchant's **own**
account: its bKash merchant account in Bangladesh, its Stripe Connect connected account elsewhere. The merchant is
the merchant of record; **Sola never holds the money and never sees card data** (Stripe-hosted Checkout only,
SAQ A). Rails follow the workspace's **country pack** (ADR-0019): BD → bKash (cash on delivery stays the checkout
default and needs no provider; no cards for Bangladeshi shoppers at launch), every other country → Stripe first.

Out of scope: merchant → Sola subscriptions (module `billing`, Flow A); posting to the ledger (books consumes our
events). Since 2026-12-02 shield's advance fee is collected here (ADR-0021 staged plan step 4: purpose `advance_fee`,
ref `sales.order`; shield.md §3.1); only advances requested before that still finish on the deprecated `wallet` kind.

## 2. Manifest summary

| Field | Value |
|---|---|
| ID / Product / Name | `payments` / `platform` / `online payments` (functional name, never a payments-led brand) |
| Colour | `#1C1917` (ink; parent family) |
| DependsOn | `identity` — `contracts.Workspace` (tenant profile + country pack, owners' e-mail for Stripe onboarding) |
| Permissions | `payments.read` (viewer and up), `payments.manage` (admin, owner: providers, settings, payment links, cancel), `payments.refund` (admin, owner) |
| Settings | `providers_enabled` (unset = the country pack's `ProvidersEnabledByDefault`: Bangladesh `[bkash, nagad]`, elsewhere none) · `attempt_ttl_minutes` 30 · `platform_fee_bps` 0 (operator-only) · `statement_descriptor` "" · `return_base_url` (operator-only) · `connect_return_url` (operator-only) · `credentials.bkash.{app_key, app_secret, username, password, base_url (operator-only), mode}` · `credentials.nagad.{merchant_id, merchant_number, merchant_private_key (secret), pg_public_key, base_url (operator-only), mode}` (2026-12-02) · `stripe.{secret_key, publishable_key, connect_webhook_secret, api_version, mode, base_url}` (**global layer only**) |
| Flags | `payments.provider.bkash.enabled` true · `payments.provider.nagad.enabled` true · `payments.provider.stripe.enabled` true (per-provider kill; founders' decision 2026-12-02: bKash and Nagad both first-class) · `payments.refunds` true · `payments.live_mode` **false** |
| Actions | `payments.reconcile_provider` {provider, since} · `payments.replay_webhook` {event_id} · `payments.expire_attempts` {as_of? — dev/test only, refused in production} · `payments.sync_connect_account` {} · `payments.sync_settlements` {since} — all tenant scope, none dangerous |
| Publishes | `payments.payment.{created,captured,failed,expired,cancelled,refunded}`, `payments.dispute.{opened,closed}`, `payments.settlement.recorded`, `payments.provider.{connected,disconnected}` |
| Consumes | none |
| Integrations | `payment.bkash`, `payment.nagad`, `payment.stripe` (kind `payment`, `internal/integrations/payment`; simulator by default) |
| Metrics | `payments_attempts_created_total{provider,purpose}`, `payments_attempts_finished_total{provider,status}`, `payments_webhooks_total{provider,result}`, `payments_refunds_total{provider,status}`, `payments_provider_errors_total{provider,op}`, `payments_amount_mismatch_total{provider}`, `payments_late_captures_total{provider}` |

## 3. Domain model

**Rail selection.** For each provider some pack offers (`bkash`, `nagad`, `stripe`) the tenant sees `available` (its
pack offers it), `enabled` (in `providers_enabled` and its kill flag on), `ready` and a `reason` when it cannot take a
new payment — first failing of `not_in_country_pack`, `provider_killed`, `disabled_for_tenant`,
`credentials_missing` (bKash, Nagad), `platform_not_configured` / `onboarding_incomplete` (Stripe), `disconnected`,
`live_mode_gated`. Readiness: bKash (or Nagad) credentials complete; Stripe platform keys present **and** the tenant's
connected account `charges_enabled`; in simulator mode every rail is ready (except an explicitly disconnected
connected account). A payment without a provider uses the pack default (bKash), else the first usable provider of the
pack. **Bangladesh (founders, 2026-12-02): bKash and Nagad are both first-class** — offered by the pack, enabled by
default (`providers_enabled` unset → the pack's `ProvidersEnabledByDefault`), each ready once the merchant's own
credentials are saved (or in simulator mode); the shopper chooses on the checkout pay-first page and on shield's advance
page, and the attempt records the chosen provider. Each provider's `refund_mode` is `api` or `manual` (Nagad: no
refund API — invariant 8). Errors: not in pack → 422
`provider_unavailable`; killed or not enabled → **503 `provider_disabled`**; not ready → 422 `provider_not_ready`;
each carries `reason`.

**Attempt** (`payments.attempts`): one try at collecting `amount` for `(purpose, ref_type, ref_id)`; attempts of a
ref are numbered 1, 2, … and the provider idempotency key is `sola:<tenant>:<purpose>:<ref_id>:<number>[:<op>]`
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
   attempt is not applied (`payments_amount_mismatch_total`).
3. **Idempotent creation.** Same `IdempotencyKey` + same request → the same attempt (an attempt whose provider call
   failed with an outage is resumed with the same provider key); different request → 422 `idempotency_key_reused`.
4. **Money is never dropped.** A capture reported after Sola closed the attempt (cancel/expiry race) is recorded
   with `late_capture = true` and `payments_late_captures_total`; closed bKash attempts are never executed.
5. **`refunded + dispute_lost ≤ captured ≤ amount`** (DB CHECKs). One pending refund per attempt (partial unique
   index); refunds above `captured − refunded − dispute_lost` → 422 `refund_exceeds_captured` [`TestRefunds`].
6. **Disputes follow verified events only** (Stripe keeps a charge "disputed" after closing); a lost dispute is
   `dispute_lost`, never a refund [`TestDisputesSettlementsAndStats`].
7. **Refunds settle once.** A refund the provider reports (webhook pull) first settles Sola's pending refund rows,
   then any remainder becomes a `origin = provider` refund (made in the provider's dashboard).
8. **Manual refunds (Nagad, 2026-12-02).** A provider without a refund API (`Capabilities.ManualRefunds`) is never
   called: `Refund` records a `pending` refund with `origin = manual` (the attempt's money does not move in Sola's
   records); the merchant refunds the payer in the Nagad merchant panel, then `POST /v1/payments/refunds/{id}/confirm
   {external_ref, note}` records it (`succeeded`, `payments.payment.refunded` → books posts the refund, sales and
   shield apply it) — or `/cancel {reason}`. The reconcile job never sends a manual refund to the provider.
   `refund_mode` (`api` | `manual`) is shown on providers and attempt details [`TestNagadRefundsAreManual`].

## 4. Data

| Table | Purpose | Notes |
|---|---|---|
| `payments.provider_accounts` | the merchant's account per rail (mode, status pending/active/restricted/disabled, `external_account_id` acct_…, charges/payouts/details flags, capabilities, requirements, connected/disconnected/synced at) | RLS; unique (tenant, provider); **global** unique (provider, external_account_id) |
| `payments.attempts` | attempts (see §3): provider ids, amounts captured/refunded/dispute_lost, fee, application fee, net, settlement JSON (FX), next action, payment method (brand/last4/expiry only), return/cancel URLs, idempotency key + request hash, failure, timestamps, `version` | RLS; unique (tenant, idempotency_key), (tenant, purpose, ref_type, ref_id, number); global unique (provider, provider_ref) |
| `payments.refunds` | refunds per attempt (`seq`, provider refund id, status, origin sola/provider/manual, external ref, reason — card numbers redacted) | RLS; one `pending` per attempt |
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
| `POST /v1/payments/providers/stripe/connect` | manage | creates/reuses the Express account on the **platform** account, returns `onboarding_url` (Stripe-hosted or TEST page) |
| `GET /v1/payments/providers/stripe/status` | read | pulls the connected account from Stripe |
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
`POST /sim/{token}/complete {outcome: approve|decline|cancel}` — the simulator TEST page API used by
`apps/checkout` (`/pay/sim/:token`) for **every** simulator session (payments, billing, Connect onboarding);
**404 outside simulator mode** and for forged tokens. The return token is `base64url(v1 | attempt | tenant ⊕
mask | HMAC)` derived from `SOLA_LINK_SECRET` (never stored).

Hooks (`/hooks/payments`): `POST /stripe` — the Connect endpoint of the team's platform account:
`Stripe-Signature` verified with `stripe.connect_webhook_secret` **before parsing** (5-minute tolerance, rotation
via comma-separated secrets), tenant from the event's `account` only (`route_account`), 404 in simulator mode.
`POST|GET /bkash` — unsigned callbacks/notifications: routed by paymentID (`route_attempt`), always a hint →
execute/query. `POST /simulator` — simulator webhooks signed with a key derived from `SOLA_LINK_SECRET`; 404
outside simulator mode. Every event is persisted under its provider event id (duplicate → 200 `duplicate`), then
processed; a provider outage leaves it `failed` with a retry job and still answers 200. A redelivery of an event
whose processing failed (or stopped for more than 2 minutes) is processed again rather than dropped as a duplicate
(review 2026-12-02: an internal failure answered 500 for the provider to retry, but the retry was swallowed). Card-like numbers in a
path or query of any payments route → 400 `card_data_rejected` (the access log never sees them).

## 6. Ports and integrations

| Port / integration | Direction | Notes |
|---|---|---|
| `contracts.Payments` | provides | `ListProviders`, `CreatePayment`, `GetAttempt`, `Refund`, `AttemptsFor` (added), `CancelAttempt` (added) — for checkout (prepaid orders), sales (refunds), shield (advance fees since 2026-12-02: purpose `advance_fee`, ref `sales.order`; shield follows `payments.payment.*` of the attempts it created). Mutating methods refuse while the module is killed (D-064) |
| `contracts.Workspace` | consumes (identity) | profile + pack on every rail decision; owners' e-mail for Connect |
| `contracts.Orders` | consumes lazily (sales) | amount validation for `sales.order` refs; payment links; seeder |
| `contracts.Contacts` | consumes lazily (crm) | seeder only (find the demo prepaid orders) |
| `payment.bkash` | uses | merchant's own credentials (tenant settings); confirm-required (execute after approval), no void, no settlements API, unsigned callbacks |
| `payment.nagad` | uses | the wallet kind's Nagad client re-homed (2026-12-02): merchant's own credentials, no execute step (verify is authoritative), no void, **no refund API** (`ManualRefunds`: `Refund` records a PENDING manual refund the merchant makes in the Nagad merchant panel and confirms with Nagad's reference — `POST /v1/payments/refunds/{id}/confirm` / `cancel`), unsigned callbacks (pull-to-verify, D-057). **First-class** in Bangladesh since the founders' decision of 2026-12-02: enabled by default, ready once `credentials.nagad` is complete |
| `payment.stripe` | uses | **platform** key (global settings) + `Stripe-Account: acct_…` on every Flow B call (direct charges, application fee = `platform_fee_bps`); Checkout Sessions, Connect Express onboarding, signed webhooks, payouts |
| simulator | uses | one per provider name, mimicking its capabilities; TEST page, signed webhooks delivered to `/hooks/<owner>/simulator`; `Dispute`, `Payout`, `CompleteOnboarding` for tests and demos |

## 7. Events

Payloads carry ids, purpose, ref, provider, mode, status and amounts **only — never PII** (types in
`internal/contracts/payments.go`: `PaymentEvent`, `DisputeEvent`, `SettlementEvent`, `ProviderEvent`). Subject =
attempt id (dispute events: attempt id; settlement: settlement id; provider: provider name).

| Event | When | Payload (until the event catalog has its §) |
|---|---|---|
| `payments.payment.created` | hosted session opened | `attempt_id, number, purpose, ref_type, ref_id, provider, mode, status, amount, amount_captured, amount_refunded, fee?, application_fee, net?, settlement?, failure_code?, late_capture?` |
| `payments.payment.captured` | money captured (pulled) | same; books posts Dr gateway clearing / Cr customer advance (ADR-0021 §9) — for purpose `advance_fee` this is the ONLY books posting of shield's advance fee (shield.advance_fee.paid of rail `payments` is ignored by books and sales: exactly once) |
| `payments.payment.failed` / `expired` / `cancelled` | closed without money (`cancelled` also for `voided`) | same |
| `payments.payment.refunded` | each refund that succeeded (Sola's or the provider's) | same + `refund {id, attempt_id, amount, status, reason, created_at}` |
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
| `attempt_ttl_minutes` | setting | 30 | attempt expiry (Stripe sessions are clamped to ≥ 31 min / ≤ 24 h; Sola voids them at its own expiry) | 5–1440 |
| `platform_fee_bps` | setting, operator-only | 0 | Sola's application fee on Stripe Connect direct charges | 0–1000; a fee is a commercial decision |
| `statement_descriptor` | setting | "" | name on the hosted page (≤ 22 chars, a letter, ≤ 12 digits: never card-like) | — |
| `return_base_url` | setting, operator-only | `http://localhost:8080` | public base URL of sola-core for the return endpoint | must be sola-core's public URL |
| `connect_return_url` | setting, operator-only | console `/payments/providers` | where merchants land after Stripe onboarding | — |
| `credentials.bkash.*` | setting (secrets masked) | — | merchant's bKash credentials; `base_url` operator-only; `mode` test/live | live needs `payments.live_mode` |
| `credentials.nagad.*` | setting (private key masked) | — | merchant's Nagad credentials (2026-12-02); `base_url` operator-only (mirrors bKash's R11 rule) | live needs `payments.live_mode` |
| `stripe.*` | setting, **global layer only** | `mode: test` | team's platform Stripe account (held by Lumetrix); tenant overrides are ignored | live needs `payments.live_mode` |
| `payments.provider.<name>.enabled` | flag (global/tenant) | true (bkash, nagad, stripe) | off → new payments 503 `provider_disabled`; webhooks, pulls and refunds continue; the other wallet keeps working | — |
| `payments.refunds` | flag | true | off → refunds 503 `refunds_disabled` | — |
| `payments.live_mode` | flag | **false** | allows live credentials (sk_live_, bKash live) | turn on only after the ADR-0021 counsel items and the rail's sandbox run |
| actions | — | — | see §2; all idempotent (pulls, original idempotency keys) | — |

## 9. Operations (runbook)

| Question | Answer |
|---|---|
| Healthy? | `GET /ops/v1/modules` → payments health: `integrations_mode`, `platform_stripe_configured`, `platform_stripe_mode`, `live_mode_allowed`, `providers_killed`, counts (`open_attempts`, `overdue_attempts`, `pending_refunds`, `failed_webhooks`, `open_disputes`); degraded when attempts are overdue > 15 min or webhooks failed. Metrics in §2. |
| Shopper paid but the order still waits | `GET /v1/payments/attempts/{id}` (webhook trail) → `POST …/sync`; or action `payments.reconcile_provider {provider}`. Missing Stripe webhooks: check the Connect endpoint secret (`stripe.connect_webhook_secret`) and `payments_webhooks_total{result="rejected"}`. |
| bKash shows paid, Sola expired | by design bKash payments are executed only while the attempt is open; an approved-but-unexecuted bKash payment is not taken. A `late_capture` row means money moved after closure: refund or reconcile with the order. |
| Kill switches | module kill (D-059/D-064): routes 503, hooks 503 (providers retry), jobs skip the tenant, port mutations refuse; provider flag: only new payments stop. |
| Replay / repair | `payments.replay_webhook {event_id}` re-pulls the event's object (raw bodies are never stored); `payments.expire_attempts` (an attempt the provider no longer knows — never created there, purged, or a simulator restarted — is closed: nothing can be captured on it; an outage keeps it open); `payments.sync_settlements {since}`; `payments.sync_connect_account`. |
| Jobs | `payments.expire_attempts` every 1 min · `payments.reconcile_pending` every 5 min (open attempts not synced for 2 min, pending refunds re-sent with their original keys) · `payments.sync_settlements` every 6 h · `payments.refresh_connect` every 1 h · `payments.process_webhook` (retry of a webhook whose pull failed; 10 attempts). Tenants come from `payments.due_tenants`. |
| Go live on a rail | close the ADR-0021 counsel items + sandbox run, set the platform keys (global layer), register the Connect webhook endpoint `https://<core>/hooks/payments/stripe` (events: checkout.session.*, payment_intent.*, charge.refunded, charge.dispute.*, account.updated, payout.paid) with the pinned API version, then flip `payments.live_mode`. |

## 10. Security and privacy

* **No card data** (SAQ A): hosted pages only; only brand/last4/expiry stored. Card-like numbers (13–19 digits,
  Luhn) are redacted from every free-text field before storage or provider calls, rejected in settings and in any
  path/query, and the module logger redacts them from every record (`cardsafe.go`) [`TestCardNumbersAreNeverLogged`].
* **Webhooks**: verify before parse (Stripe HMAC with tolerance; simulator HMAC); unsigned bKash = hint + pull;
  dedupe by event id; routing by provider-issued ids through SECURITY DEFINER functions — metadata `sola_tenant`
  is never trusted for Stripe; Connect events must name the tenant's own account.
* **Secrets**: merchant credentials are write-only settings, masked in every response and the audit trail; the
  platform Stripe account is global-only and invisible to merchants; URLs Sola calls or redirects to are
  operator-only (BUG-0190 pattern).
* **RLS** on every table; webhook ingress and sweeps use only routing functions that return tenant ids.
* **Live money gated** by `payments.live_mode` (default off) and by the adapters' `live_enabled`.
* No PII in tables or events (payer details go to the provider only).

## 11. Testing

`SOLA_TEST_DATABASE_URL=… go test -p 2 ./internal/modules/payments/...` — unit tests (Luhn/redaction, return
tokens, settings rules, schema/defaults, state helpers) and DB integration tests with testkit: rails per pack and
kill switch; bKash flow through the simulator (TEST page, signed hint, execute, return redirect, idempotency,
events without PII); decline/cancel/expiry; refunds (permission, limits, flag, single event per refund); amount
validation against orders; tenant isolation; Stripe Connect + Checkout + webhooks in **live mode against an
httptest fake Stripe** (forged/expired/tampered/replayed signatures, duplicate events, direct-charge headers,
application fee, refunds, disputes, live gate); settings masking and operator-only keys; card numbers never
logged; disputes, settlements, stats, ops actions, reconcile job, Connect onboarding in the simulator; idempotent seed;
Nagad first-class (enabled by default in BD, absent elsewhere; approve / decline / expiry through the simulator; kill
switch per provider; manual refunds confirm / cancel — `nagad_test.go`). shield's tests drive
the advance fee through this module and its simulator (shield.md §11).

## 12. Known limitations and open questions

| Limitation / question | Impact | Owner | Tracking |
|---|---|---|---|
| Two concurrent attempts for one order can both be paid (only paid attempts count toward the order total) | rare over-collection; refund manually | payments + checkout | checkout should cancel the previous attempt (`CancelAttempt`) before opening a new one |
| `statement_descriptor` is not sent to Stripe (the kind's `PaymentRequest` has no field) | descriptor only labels the hosted page line | payment kind | change request in the report |
| Stripe refund failures after `pending` are seen only by the reconcile job (adapter maps no `charge.refund.updated`) | delay ≤ 5 min | payment kind | change request |
| Simulator and Stripe disagree on whether `AmountRefunded` includes lost disputes; payments compensates | none today | payment kind | reported |
| Webhook events are kept indefinitely (digests only) | table growth | payments | add a retention job |
| No auto-drafted incident on provider error rate (ADR-0021 §10) | ops watches metrics/health | ops + payments | next phase |
| Seeded historical attempts are unknown to the in-memory simulator (refunds of them fail at the provider) | demo only | payments | — |
| Counsel items (tax, settlement attribution, bKash terms, licensing, PCI, chargebacks) | live traffic blocked | founders / counsel | ADR-0021 |

## 13. Change history

| Date | Change | PR / ADR |
|---|---|---|
| 2026-12-01 | Module built: rails by pack, bKash + Stripe Connect, simulator TEST page API, webhooks, refunds, disputes, settlements, jobs, actions, seed | ADR-0021 |
| 2026-12-02 | shield's advance fee collected through `contracts.Payments` (ADR-0021 step 4); `payment.nagad` adapter (wraps the wallet Nagad client), `credentials.nagad`, migration 0003; Nagad simulator mimics Nagad (no execute, no refunds) | ADR-0021, shield.md §3.1 |
| 2026-12-02 | Founders' decision: **Nagad first-class** next to bKash in Bangladesh — enabled by default (pack `ProvidersEnabledByDefault`, flag default on), manual refunds (origin `manual`, confirm / cancel endpoints, `refund_mode`), migration 0004 (backfill) | founders 2026-12-02 (supersedes the "off by default" decision point) |
