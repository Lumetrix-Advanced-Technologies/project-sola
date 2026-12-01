# billing — sola (platform) · Billing module

> Status: Living · Owner: billing team · Created 2026-12-01 · Last reviewed 2026-12-01
> Manifest: `services/core/internal/modules/billing/module.go` · Version: 0.1.0 · Tier: platform
> Decision: [ADR-0021](../../adr/0021-payment-providers.md) (Flow A) · Rails: [ADR-0019](../../adr/0019-country-packs.md) country packs

## 1. Purpose

billing is **Flow A** of ADR-0021: a merchant (tenant) pays **SOLA** for its Sola subscription. It owns the plan
catalog, the one current subscription per workspace, the platform invoices, dunning, owner notices and
entitlements, and maps subscription state onto `platform.tenants` (plan label, `tenant_suspended`).

The **rail follows the workspace's country pack** (via `contracts.Workspace`, never by branching on a country code):

| Pack | Rail | Collection | Currency | Legal issuer (settings) | Who renews and retries |
|---|---|---|---|---|---|
| BD | `bkash` | `sola_managed` | BDT | `issuer_bd`: "patiHash · SOLA team" | billing: an invoice and a bKash pay link each cycle, Sola-run dunning |
| every other country (INTL) | `stripe` | `provider_managed` | USD (AUD for Australia) | `issuer_intl`: "Lumetrix · SOLA team" | Stripe Billing on the team's Stripe account; billing mirrors verified webhooks |

The collection is chosen by **capability** (`payment.Capabilities.Recurring`), not by provider name: a provider
that runs subscriptions itself is `provider_managed`, any other is paid by link per cycle (`sola_managed`). Sola is
presented as one SOLA team; entity names appear only as the legal issuer on invoices and the subscription summary
(`legal_issuer`) — counsel item 1 of ADR-0021 decides the final wording, which is a setting.

Out of scope: shopper → merchant payments (`payments`, Flow B), the ledger (Sola's own revenue is not booked in a
tenant's books), usage metering (limits are published; enforcement of quotas belongs to the modules that count),
email delivery (none exists: notices are stored for the console).

Nothing moves real money: in `SOLA_INTEGRATIONS_MODE=simulator` (dev, test) every provider is the `payment`
kind's simulator; live credentials additionally need settings `mode=live` **and** flag `billing.live_mode`
(ADR-0021 gate: counsel items and a sandbox run per rail first).

## 2. Manifest summary

| | |
|---|---|
| Depends on | `identity` (`contracts.Workspace`: profile + country pack, owners) |
| Provides | `contracts.Billing` (`Subscription`, `Entitlements`) |
| Consumes | `identity.tenant.created` (starts the trial) |
| Publishes | `billing.subscription.{started,updated,past_due,suspended,reactivated,cancelled}`, `billing.invoice.{issued,paid,voided}`, `billing.payment.failed` |
| Permissions | `billing.read` (owner, admin, accountant), `billing.manage` (owner only) — see §10 |
| Flags | `billing.suspend_on_nonpayment` (on), `billing.enforce_entitlements` (off), `billing.live_mode` (off) |
| Actions | `billing.set_plan`, `billing.extend_trial`, `billing.mark_invoice_paid` (dangerous), `billing.void_invoice` (dangerous), `billing.run_dunning` (global), `billing.sync_from_stripe`, `billing.reactivate_tenant` |
| Jobs | `billing.sweep` (every hour) → `billing.tenant` (one per workspace needing attention) |
| Integrations | `payment.bkash`, `payment.stripe` (kind owned by `payments`), with the team's PLATFORM credentials |
| Metrics | `billing_invoices_issued_total{rail,kind}`, `billing_invoices_paid_total{rail}`, `billing_payments_failed_total{rail}`, `billing_webhooks_total{provider,outcome}`, `billing_subscription_transitions_total{to}`, gauges `billing_subscriptions{status}`, `billing_mrr_minor{currency}` (refreshed by health) |

## 3. Domain model

### 3.1 Plans (settings)

The catalog is the global setting `plans` (editable in ops): `{code, name, name_bn, description, prices
{CUR: {amount_minor, interval, placeholder}}, trial_days, entitlements {modules[], limits{seats, orders_per_month,
ai_conversations, shield_checks}}}`. Defaults (PRD v2 §10; international prices are flagged `placeholder`):

| Code | BDT / month | USD | AUD | Modules (platform tier is always on) | Limits (seats / orders / AI / shield) |
|---|---|---|---|---|---|
| `free` | Tk 0 | 0 | 0 | core (books, stock, crm, sales, payments) + closer, checkout | 1 / 50 / 100 / 50 |
| `closer` | Tk 1,490 | 12 | 19 | core + closer, checkout | 3 / ∞ / 500 / 100 |
| `shield` | Tk 1,490 | 12 | 19 | core + shield | 3 / ∞ / 100 / 1,000 |
| `books_stock` | Tk 1,490 | 12 | 19 | core | 3 / ∞ / 100 / 50 |
| `growth` (trial plan, 14 days) | Tk 4,990 | 39 | 59 | core + closer, checkout, shield, live, pulse, try, play | 5 / ∞ / 1,000 / 1,000 |
| `scale` | Tk 14,990 | 119 | 179 | as growth | 20 / ∞ / 10,000 / 10,000 |

A plan is offered to a workspace only in its billing currency. The settings rules that JSON Schema cannot express
(unique codes, a free `free_plan`, an existing `trial_plan`, ascending unique dunning days, one prefix per rail,
issuer names and time zones) are checked on every read: a broken catalog answers **503 `billing_settings_invalid`**
and degrades health instead of charging a wrong price.

### 3.2 Subscription lifecycle

```
            identity.tenant.created / first /v1/billing call
                              │
                     trialing (trial_plan, trial_days)
         buy a plan ─────────┼────────── trial ends (trial_end_action)
   (subscribe invoice paid / │            downgrade_to_free → active on free
    Stripe checkout verified)│            require_payment  → active + renewal invoice
                             ▼
                          active ── period end (sola_managed) → renewal invoice (+ pay link)
                             │                 cancel_at_period_end → cancelled (free plan)
          invoice unpaid one day after the due date
                             ▼
     past_due ── reminders on dunning_schedule_days [0, 3, 7] ── last reminder ──► grace
                                                                                    │ + grace_days (7)
     payment (any time) ◄────────────────────────────────────────────────────── suspended
     → active, tenant active again (billing.subscription.reactivated)          (tenant_suspended path)
```

* **Day 0** is the invoice's due date (`payment_terms_days` after issue, default 0): reminder 0 is stored and the
  banner says "due", the subscription is still `active`. **Day 1**: `past_due` (`past_due_since` = the due date).
  Reminders on days 3 and 7; at the last reminder `grace` (final notice with the suspension date); at
  `last reminder + grace_days` (day 14) **suspended** when flag `billing.suspend_on_nonpayment` is on (default),
  otherwise a single `suspension_skipped` record and the workspace stays in `grace`.
* Suspension goes through the **existing `tenant_suspended` path**: `platform.tenants.status = suspended`
  (Deps.Platform.Tenancy), committed in the same platform transaction as the subscription change, its event and
  audit record. It never touches module enablement (identity, ops, billing stay enabled).
* **A payment ends dunning at any stage**; a billing suspension is lifted at once (tenant `active`,
  `billing.subscription.reactivated`), and a period that already ran out restarts at the payment. A suspension
  made by an operator for another reason is **never** lifted by billing (`suspended_by_billing`).
* **Plan changes** (proration policy): on the bKash rail a paying workspace's change applies at the **next cycle**
  (`pending_plan_code`; the renewal invoice is for the new plan); a trialing, free or cancelled workspace buys the
  plan **now** (a `subscribe` invoice; unpaid ones are voided after `checkout_invoice_ttl_days`, without dunning).
  On the Stripe rail see §6.2.
* **Cancel** = at the period end (the trial runs out too); the workspace then lands on `free_plan` with status
  `cancelled`. **Resume** clears it (Stripe: through the customer portal, §12).
* A late sweep takes every overdue step at once; every step is idempotent (state checks under `FOR UPDATE`,
  dunning records unique per `(tenant, dedupe_key)`).

### 3.3 Invoices

* Numbers are `<prefix>-<year>-<seq ≥6 digits>` — `SOLA-BD-2026-000001`, `SOLA-INT-2026-000001` — **gapless per
  rail and year**: the counter row (`billing.invoice_sequences`) is incremented with `UPDATE … RETURNING` inside the
  transaction that inserts the invoice, so a rollback releases the number and concurrent issues serialise. A voided
  invoice keeps its number. The year is taken in the issuer's time zone (`issuer_*.timezone`).
* Kinds: `subscribe` (plan purchase), `renewal` (next period; dunning applies), `provider` (a Stripe invoice
  mirrored when `invoice.paid` / `invoice.payment_failed` arrives, numbered on the international sequence).
* Statuses: `open` → `paid` | `void` (`draft` and `uncollectible` are reserved). The legal issuer is copied onto
  every invoice when it is issued.
* Every open Sola-collected invoice has a **stable public pay link** `GET /public/v1/billing/pay/{token}`: each
  click reuses the open provider attempt while its hosted page is valid, otherwise opens a new attempt (attempt
  number in the idempotency key `sola:<tenant>:invoice:<invoice id>:<n>`). It works while the workspace is
  suspended (see §10).

### 3.4 Entitlements

`contracts.Billing.Entitlements(tenant)` returns the plan's modules and limits (a workspace without a subscription
row gets the trial plan's, so workspaces that predate billing keep every module). With flag
`billing.enforce_entitlements` on (default **off**: advisory in dev), every plan change makes the plan's modules —
plus their `DependsOn` closure — the workspace's enabled modules through `Tenancy.SetModuleEnabledTx`;
platform-tier modules (identity, ops, billing) are never touched.

## 4. Data (schema `billing`)

| Table | Notes |
|---|---|
| `subscriptions` | one per tenant (`UNIQUE (tenant_id)`): plan, pending plan, rail, collection, status, currency, amount, interval, period, trial end, cancel flag, provider customer / subscription ids, checkout ref, `past_due_since`, `grace_until` (ops extension), `suspended_at`, `suspended_by_billing`, `version` (optimistic concurrency) |
| `invoices` | number (unique), kind, plan, period, lines (jsonb), amount + currency, status, issued / due / paid / voided, legal issuer (jsonb), provider, provider invoice id (unique per provider), current attempt + attempts + provider page URL / expiry, payment ref |
| `dunning_events` | what the sweep did; `UNIQUE (tenant_id, dedupe_key)` makes every step happen once |
| `notifications` | owner notices for the console (recipients = owner user ids from `contracts.Workspace.Owners`; no email infrastructure yet) |
| `webhook_events` | verified provider events processed; `UNIQUE (provider, event_id)` (dedupe across tenants) |
| `invoice_sequences` | `(prefix, year) → last_value`; platform-level counter, **no tenant_id and no RLS** (it holds no tenant data) |

Every tenant table has `tenant_id` and forced RLS. Subscription transitions run in **one platform transaction**
(`InPlatformTx`) because they commit together with `platform.tenants` (plan label, suspended / active) and
`platform.tenant_modules`; every billing statement still filters on `tenant_id`. Reads and invoice-attempt writes
use tenant transactions. The only cross-tenant reads are the sweep's candidate scan (ids only) and the ops-facing
health statistics.

## 5. API

Tenant (`/v1/billing`, read = `billing.read` + owner / admin / accountant, manage = `billing.manage` + owner):

| Method | Path | |
|---|---|---|
| GET | `/subscription` | summary + rail, collection, issuer, next invoice, open invoice, **banner** (`state`, severity, message, pay URL, due / suspend dates), entitlements, notices, `provider_mode` (TEST badge). Starts the trial when the workspace has no subscription. |
| GET | `/plans` | catalog priced in the billing currency (`current`, `pending`, `placeholder`) |
| POST | `/subscription/checkout` `{plan_code}` | → `{subscription, invoice?, next_action, scheduled}` (bKash pay page / Stripe Checkout URL, or a scheduled change) |
| POST | `/subscription/change-plan` `{plan_code}` | same rules (§3.2, §6.2) |
| POST | `/subscription/cancel` · `/subscription/resume` | at period end · undo (Stripe: portal) |
| POST | `/portal` | Stripe customer portal URL (422 `portal_not_available` on the bKash rail) |
| GET | `/invoices` · `/invoices/{id}` | paged, newest first; open invoices carry `pay_url` |
| POST | `/invoices/{id}/pay` | → `{invoice, next_action}` (Stripe-collected invoices: the portal) |
| GET | `/notifications[?all=true]` · POST `/notifications/{id}/dismiss` | owner notices |
| GET | `/dunning` | dunning record |

Public (`/public/v1/billing`, no auth, rate limited): `GET /pay/{token}` (→ 303 provider page, or the console
`?result=paid|closed`), `GET /return/{token}` (the provider sends the payer back; **pull-to-verify**, then 303 to
`console_billing_url?result=paid|active|pending|failed|cancelled&invoice=`).

Hooks (`/hooks/billing`): `POST /stripe` (Stripe-Signature, billing's own endpoint secret), `GET|POST /bkash?t=<return
token>&paymentID=&status=` (unsigned hint → pull), `POST /simulator` (payment simulators; simulator mode only;
only the instance names `simulator`, `bkash`, `stripe`).

## 6. Ports and integrations

### 6.1 bKash rail (sola_managed)

`CreatePayment` on the team's bKash merchant account (`credentials.bkash.*`, purpose `invoice`, reference = invoice
id, return / callback URL = the signed return link). bKash's callback is unsigned: the attempt is pulled
(`Retrieve`), an approved one is executed (`Capture`, `ConfirmRequired`) — on the callback's `status=success` hint
too, because bKash's query reports an approved payment as `Initiated` (open) until it is executed; a refused execute
falls back to the pulled state — and the invoice is paid only when the captured amount and currency equal the
invoice (else a `payment_failed` record with `amount_mismatch`). Money captured for an invoice that was closed
meanwhile (voided by a plan change, paid by a concurrent attempt) is never dropped: it is recorded on the voided
invoice (`payment_ref`), audited (`billing.payment.unapplied`) and shown to the owner (`payment_unapplied` notice). The
provider is never called inside a database transaction (the simulator delivers webhooks synchronously into the
server).

### 6.2 Stripe rail (provider_managed)

* `CreateCustomer` once per workspace on the team's account (receipts to the oldest owner's email), then
  `CreateSubscriptionCheckout` (mode=subscription, inline `price_data`, `trial_period_days` = the rest of the Sola
  trial, metadata `sola_tenant`, `sola_plan`; success URL carries `{CHECKOUT_SESSION_ID}`).
* State is **mirrored from verified webhooks**: the event only routes; the subscription is pulled
  (`RetrieveSubscription`) and copied (status, plan from `sola_plan`, price, period, cancel flag). A subscription of
  another customer, a Connect event (`account` set) or another owner's event is ignored. `invoice.paid` /
  `invoice.payment_failed` are mirrored as Sola invoices; a failure starts the same grace / suspension clock as the
  bKash rail (Stripe sends its own reminders).
* **Change plan**: the payment port has no subscription update yet, so a workspace with a Stripe subscription gets a
  new checkout for the new plan whose trial runs to the end of the paid period; when the new subscription is
  verified it becomes current and the old one is cancelled (immediately, no refund — the old period was paid in
  full). Requested from the payments owner: `UpdateSubscription` (price change with `proration_behavior`), after
  which Stripe prorates as ADR-0021 intends. **Resume** goes through the customer portal for the same reason
  (no "un-cancel" in the port).

## 7. Events

| Type | When | Payload (no PII) |
|---|---|---|
| `billing.subscription.started` | trial created; a paid plan starts | `SubscriptionEvent`: `subscription_id, plan, previous_plan, pending_plan, status, previous_status, rail, collection, currency, amount_minor, interval, current_period_end, trial_end, cancel_at_period_end, past_due_since, reason` |
| `billing.subscription.updated` | plan scheduled / changed, renewal, trial extended, grace, mirror | same |
| `billing.subscription.past_due` | an invoice is overdue / a card payment failed | same |
| `billing.subscription.suspended` | grace ended (flag on) | same (`reason: nonpayment`) |
| `billing.subscription.reactivated` | a payment / ops lifted a billing suspension | same |
| `billing.subscription.cancelled` | the paid plan ended (cancellation, Stripe deletion) | same |
| `billing.invoice.issued` / `.paid` / `.voided` | invoice lifecycle | `InvoiceEvent`: `invoice_id, subscription_id, number, kind, plan, rail, status, currency, amount_minor, period_start, period_end, due_at, paid_at, reason` |
| `billing.payment.failed` | a provider attempt failed / mismatched / a Stripe invoice failed | `invoice_id, subscription_id, rail, provider, failure_code, currency, amount_minor` |

The section for billing in `kb/architecture/event-catalog.md` is pending (that file is not owned by billing).

## 8. Settings, flags and actions

Settings are **global only**: billing always reads `defaults ⊕ global` (a tenant override is ignored).
`plans`, `free_plan`, `trial_plan`, `trial_days_default` (14), `trial_end_action` (`downgrade_to_free`),
`trial_reminder_days` (3), `dunning_schedule_days` ([0, 3, 7]), `grace_days` (7), `payment_terms_days` (0),
`checkout_invoice_ttl_days` (7), `invoice_prefixes` ({bkash: SOLA-BD, stripe: SOLA-INT}), `issuer_bd` /
`issuer_intl` ({name, address, tax_id, timezone}), `public_api_base_url` and `console_billing_url` (operator only),
`credentials.bkash.{app_key, app_secret, username, password}` (writeOnly, masked by ops) and `.base_url`,
`stripe.{secret_key, webhook_secret}` (writeOnly) and `stripe.{api_version, base_url}`, `mode` (test | live).

Actions (all audited by the platform; tenant-scoped ones take `tenant_id` from the action call):

| Action | Notes |
|---|---|
| `billing.set_plan {plan_code, reason?}` | comp / migration: the plan starts now without payment. 409 while unpaid or for a Stripe-managed subscription (change it in Stripe, then sync). |
| `billing.extend_trial {days}` | only a Sola trial (not a Stripe one) |
| `billing.mark_invoice_paid {invoice_id, reference}` | **dangerous**; manual reconciliation (`payment_ref = manual:<reference>`), applied like a payment |
| `billing.void_invoice {invoice_id, reason}` | **dangerous**; voiding the unpaid renewal forgives it: dunning ends, a billing suspension is lifted |
| `billing.run_dunning {as_of?, tenant_id?}` | global; runs the sweep now and returns a report; `tenant_id` restricts it to one workspace (always pass it with a dev `as_of` on a shared stack: without it every workspace is renewed, dunned and suspended as of that time); `as_of` refused in production |
| `billing.sync_from_stripe` | pull + mirror the Stripe subscription |
| `billing.reactivate_tenant {days?, reason?}` | lifts a billing suspension without payment: status `grace` with `grace_until = now + days` (default grace_days) |

## 9. Operations (runbook)

* **Health**: database, `contracts.Workspace`, valid settings, provider configuration (degraded in live integration
  mode without Stripe / bKash credentials), subscription counts per status, **MRR per currency** (active + dunning
  subscriptions; yearly prices / 12), last sweep report.
* **A merchant paid but billing did not notice** (lost webhook): `billing.sync_from_stripe` (card) or open the
  invoice's pay link (bKash: the open attempt is pulled and executed); for money received outside the rail,
  `billing.mark_invoice_paid` with the transaction reference.
* **A merchant needs time**: `billing.reactivate_tenant` (lifted now, `days` more before a new suspension) or
  `billing.extend_trial`.
* **Stop suspensions platform-wide**: flag `billing.suspend_on_nonpayment` off (dunning stops at grace).
* **Kill switch**: the module kill switch stops checkout, payments, the sweep (paused, not dead-lettered) and the
  public pay link; verified webhooks keep their dedupe record and are retried by the provider.

## 10. Security and privacy

* No card data: card entry is Stripe-hosted only (SAQ A); requests carry ids, amounts and metadata.
* Webhooks are verified before parsing; forged, tampered, unsigned and expired bodies are 401 and change nothing;
  replays are acknowledged as duplicates. Unsigned bKash hints and client redirects are never trusted: the attempt is
  pulled, its reference and tenant checked, amount and currency matched (D-057).
* Public links are HMAC-signed with a key derived from `SOLA_LINK_SECRET` (label `sola/billing/link/v1`), carry the
  tenant (needed under forced RLS) and expire (pay links 120 days after the due date, return links 7 days).
* **Suspended workspaces can still pay.** The platform guard returns 403 `tenant_suspended` on every `/v1` route
  (billing included) and identity refuses sessions for suspended workspaces, so the public pay link deliberately
  skips the tenant-status check (kill switches still apply). Every dunning notice and the banner carry it.
* **Roles.** The platform RBAC map grants every `*.read` key to every role and every key to admin; billing narrows
  `billing.read` to owner / admin / accountant and `billing.manage` to the owner with an extra role gate in its
  router (requested from platform: express both in `rbac`).
* Events carry no PII; notifications store owner user ids, not emails; credentials are never logged
  (`payment.Credentials` masks itself) and ops shows them masked.

## 11. Testing

`services/core/internal/modules/billing/*_test.go` (unit + DB integration through testkit; `contracts.Workspace` is a
fake that embeds the interface, the payment simulators deliver webhooks into the router in-process):
rail selection per pack and collection per capability; gapless numbering per rail (including a rolled-back issue
and a superseded invoice); the dunning state machine with a fixed clock (day 0 / 1 / 3 / 7 / 14, late sweep, ops
extension) and end to end (past_due → grace → suspended → reactivated by paying the public link while the API is
closed); flag off; operator suspension kept; trial reminder / end; scheduled change at renewal; cancel / resume;
bKash approve / decline / retry and the lost-webhook hint; Stripe through the simulator (trial, renewals, failure →
suspension → recovery, plan change replacing the subscription, portal, cancellation); the **real Stripe adapter
against an httptest fake** (request shapes, idempotency keys, signed fixture events, forged / tampered / unsigned /
expired refused, replay dedupe, foreign customer and Connect events ignored, invoice mirroring, deletion); tenant
isolation and forced RLS; owner-only manage; ops actions (confirmation, audit, `as_of`); entitlement enforcement
never disabling platform modules; settings schema and rules; the periodic job path; the demo seed (idempotent, no
dunning); health counts and MRR.

## 12. Known limitations and open questions

1. **Payment port gaps** (requested from the payments owner): `UpdateSubscription` (Stripe price change with
   proration — today a replacement checkout, §6.2) and clearing `cancel_at_period_end` (today: the portal).
2. **Suspended workspaces cannot reach the console** (identity refuses the session, the guard refuses `/v1`): they
   pay through the public pay link in their notices. Requested from platform / identity: an owner-only,
   billing-only session for suspended workspaces.
3. **RBAC** cannot express "read for owner, admin and accountant" or "owner only"; billing gates roles itself.
4. bKash recurring (agreement) charging is not used: a pay link per cycle until bKash confirms agreement terms
   (ADR-0021 counsel item 3).
5. Tax (VAT / Mushak, GST) is not computed: invoice lines are net prices; the issuer's `tax_id` is a setting
   (counsel item 1).
6. The event catalog section for billing is pending (§7).

## 13. Change history

* 2026-12-01 — 0.1.0: first version (ADR-0021 Flow A): plans, subscriptions, invoices, dunning, suspension through
  `tenant_suspended`, entitlements, bKash and Stripe rails, ops actions, demo seed.
