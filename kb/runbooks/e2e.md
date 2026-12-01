# Runbook — End-to-end suite (`make e2e`)

> Status: **Living** · Owner: Platform (verification) · Created 2026-12-01 · Last reviewed 2026-12-02 (payments and billing scenarios, ADR-0021)
> Code: `services/core/e2e/` (Go, stdlib only, black-box over HTTP) · Target: `make e2e`

The E2E suite drives a **running** stack the way a customer (public checkout, play and advance-payment
pages, the payment simulators' TEST page), a merchant (tenant API), an operator (`/ops/v1`) and the providers (signed
courier, telephony, wallet and payment callbacks) would, and asserts on the module under test **and** on the state
other modules derived from it (books, crm, pulse, shield, stock, live, play, payments, billing) through their own
APIs. It exists to catch integration bugs that per-module tests (fakes for every port) cannot see.

## 1. Run it

```bash
make up && make migrate && make seed      # once: infra + schema + demo tenant "Dhaka Threads"
make run                                  # sola-core on :8080 (role all: API + workers), sola-brain optional
make e2e                                  # whole suite, ~80 s (one live lock must expire: ~60 s of it)
make e2e E2E_RUN=TestRefusal              # one scenario (regex over test names)
make e2e E2E_RUN='TestPayments|TestBilling' # the payments and billing scenarios (ADR-0021), ~5 s
```

`go test ./...` stays hermetic: the package skips itself unless `SOLA_E2E_BASE_URL` is set (`make e2e` sets it).

| Variable | Default | Meaning |
|---|---|---|
| `SOLA_E2E_BASE_URL` | — (skip) | sola-core base URL. Only local hosts (`localhost`, `127.0.0.1`, `*.localhost`, `*.test`) unless `SOLA_E2E_ALLOW_REMOTE=1` — the suite creates data, flips tenant settings and engages kill switches |
| `SOLA_E2E_PASSWORD` | `SOLA_SEED_PASSWORD`, else `sola-dev-password` | password of the seeded users (dev only) |
| `SOLA_E2E_OWNER_EMAIL` / `_ACCOUNTANT_EMAIL` / `_OPS_EMAIL` | `owner@dhakathreads.test` / `accounts@dhakathreads.test` / `ops@sola.local` | logins |
| `SOLA_E2E_WEBHOOK_SECRET` | `SOLA_LINK_SECRET`, else the `.env.example` value | HMAC key the simulator providers sign webhooks with (`X-Sola-Signature`); the payment simulators sign with a key derived from it |
| `SOLA_E2E_WAIT_SECONDS` | 20 | how long asynchronous effects (events, consumers, jobs) are awaited |
| `SOLA_E2E_RUSH` | 12 | concurrent buyers in the inventory race (> 60 from one IP meets the public rate limit) |
| `SOLA_E2E_KEEP_DATA` | — | `1` keeps the scenario products in the catalog (they are archived otherwise) |

The stack must run with `SOLA_INTEGRATIONS_MODE=simulator` (never against real providers).

## 2. Scenarios

| Test | What a user does | What is asserted across modules |
|---|---|---|
| `TestQuoteToCash/{auto_approve,voice_confirm,advance_fee}` | Banglish chat with the closer agent (sandbox) → checkout link → public page + submit (Idempotency-Key, replay, resubmit) → shield decision → (call confirmed by the signed telephony webhook / advance paid through the bKash simulator) → parcel → courier "delivered" webhook | price in the chat = stock's seasonal quote = page = order line; invalid phone not "noted"; shield what-if decision = real decision; assessment reasons; order paid/due; books invoice paid, entries balanced, COD on the courier receivable, trial balance + integrity; crm stats; pulse economics add up; conversation `ordered` |
| `TestRefusal` | approved COD order dispatched, courier reports "returned / refused" | order refused; credit note for the whole invoice; RTO loss = shield's return fee; COGS taken back; unit restocked; shield local history `rl=1`; **another merchant** sees the network outcome only as k-suppressed; crm `refused_count`; pulse loss |
| `TestLiveCommerce` (+`/expired_lock`) | live session featuring `A2`; comments `A2 2ta`, `#A2 x1`, `A২ ২টা`, a price question; checkout through a private link; staff release; session end; a 1-minute lock left to expire | parse (code, qty, Bangla digits); locks reserve stock with the TTL; private replies sent; the order adopts the reservation and the claim converts; releases/expiry free stock, dead links 404, reservation `expired` |
| `TestPlayVoucher` | spin-the-wheel campaign → personal game link → public play (idempotent tap) → order with the voucher → cancel before dispatch | discount applied by sales, voucher redeemed (not reusable), released by the cancellation and usable again; stock released; crm `cancelled_count`; pulse |
| `TestInventoryConcurrency` | 12 customers submit for the last 3 units at once; 6 identical taps on one link; 15 live viewers comment the code of the last 3 units at once | exactly 3 orders, the rest `insufficient_stock`; never negative stock; one order per link; exactly 3 live locks |
| `TestOperatorControl/*` | operator: tenant kill switch (routes **and** consumers), settings through `/ops/v1`; merchant RBAC | 503 `module_killed` only for that tenant; a killed shield does not assess the tenant's orders until release; 422 `settings_invalid` with per-field errors; a valid change is visible at once on the public checkout page and quote; accountant/viewer/merchant 403s; revoked API key 401 |
| `TestTenantIsolation` | a workspace signed up through the public form | none of Dhaka Threads' ids in ~36 list endpoints (payments and billing included); searches, direct reads and cross-tenant writes refused (a demo payment attempt cannot be read, refunded or synced; no payment link on a demo order) |
| `TestPaymentsBkashPrepaid` | BD checkout page → "Pay now with bKash" (`online:bkash`, never a card) → submit (idempotent) → TEST page **approve** → the payer's return redirect → partial refund through `POST /v1/payments/attempts/{id}/refund` | draft order holds its stock; one attempt for the order total; bKash executes only on the pulled approval; order draft → `pending_verification` (paid) → shield `auto_approve` reason `PREPAID` → dispatched, parcel COD 0; books: capture = Dr bKash merchant wallet / Cr customer advances (posting key `attempt:<id>:captured`), applied to the invoice at dispatch; refund: accountant 403, too much 422 `refund_exceeds_captured`, attempt `partially_refunded`, books outbound refund Dr customer advances / Cr wallet, invoice and sales order show the same paid / due; ledger balanced |
| `TestPaymentsDeclineAndExpiry/{decline_then_retry,expiry_then_cash_on_delivery}` | TEST page **decline** → retry (`POST /public/v1/checkout/orders/{token}/pay`) → approve; an attempt left to **expire** (ops `payments.expire_attempts {as_of}`) → late approval → cash on delivery (`…/cod`) | hold released on decline / expiry and taken again on retry; attempt #2 captured, books holds one capture; the expired bKash session is never executed; COD fallback idempotent, then `409 cod_chosen` for pay; order confirmed as COD, parcel collects the total, nothing booked from payments |
| `TestPaymentsWebhooks/*` | replay of a delivered simulator webhook; a new notification about a settled payment; a bKash callback hint; forged / expired signatures; a forged `Stripe-Signature` | replay → `duplicate`, processed once; re-notification and hint pull but change nothing (one `payments.payment.captured`, one books payment, order paid once); forged → 401, outside the 5-minute window → 401, `/hooks/payments/stripe` 404 in simulator mode, `/hooks/billing/stripe` 401; the open attempt, its trail and its draft order unchanged |
| `TestPaymentsInternational` | a workspace signed up with country **AU** | pack `INTL`, providers available = stripe only; AU cannot enable bkash and the demo (BD) workspace cannot enable stripe (422 `provider_unavailable`, `not_in_country_pack`); Stripe Connect onboarding on the TEST page → charges enabled; checkout offers only `online:stripe` in AUD; approve → captured, card shown as brand + last four only; order confirmed and paid; the AU workspace's books post Dr card clearing 1156 / Cr customer advances 2310 in AUD; trial balance balanced |
| `TestBillingBkash` | a fresh BD workspace buys `closer` → bKash TEST page; then `billing.run_dunning {tenant_id, as_of}` steps it through its renewal: due → +1 d → +7 d → +14 d; the owner pays the stable pay link | rail bkash / sola_managed / BDT, issuer "… · SOLA team"; `SOLA-BD-` invoice paid → active; ops panel in good standing; renewal invoice (day 0 still active, banner `invoice_due`) → `past_due` → `grace` (banner with the pay link) → **suspended**: every `/v1` route 403 `tenant_suspended`, platform tenant suspended, login refused; paying the link (works while suspended) → active at once, tenant active, invoice paid, dunning record has past_due / grace / suspended; the paid link no longer opens a payment |
| `TestBillingStripe` | a fresh AU workspace: ops `billing.set_plan free` (trial over) → card checkout of `closer` (TEST page) → customer portal → cancel at period end | rail stripe / provider_managed / AUD, simulator mode badge; portal 422 before a plan; state mirrored from verified webhooks (never the redirect) → active on closer; portal redirect; cancel scheduled (still active until the period end), idempotent; ops shows the scheduled cancellation |
| `TestPaymentsOps/{billing_panel,providers_and_health,provider_kill_flag}` | operator: overview billing block, a workspace's billing, integrations view, module health; per-tenant flag `payments.provider.bkash.enabled` off | subscription counts and BDT MRR; demo subscription = the merchant's own view; masked credential presence, each path once (no billing platform secrets); simulator mode, live mode gated; with the flag off: provider `killed` (`provider_killed`), a payment link answers **503 `provider_disabled`**, checkout drops `online:bkash` (COD stays, submitting it is 400 `payment_method` `not_available`) — and the payment started before the switch still completes through its webhook; restored afterwards |

Decision paths are forced only through shield's documented levers: the simulators' phone-digit rules
([integrations-simulator.md §3](integrations-simulator.md)) and, for the duration of one sub-test, the demo
tenant's `new_customer_policy` (+ `voice_quiet_hours` disabled so the call is placed at any hour). Every changed
setting is restored when the test ends, also when it fails.

Payments and billing (ADR-0021) are driven only through documented surfaces:

* the payment simulators' **TEST page API** (`GET|POST /public/v1/payments/sim/{token}[/complete]`, what
  `apps/checkout` `/pay/sim/:token` calls; 404 outside simulator mode) — approve / decline / cancel; the simulator
  then delivers its signed webhooks to the owning module itself;
* **simulator webhooks played by the suite** (`SimHook`): signed `X-Sola-Signature: t=…,v1=…` with the simulators'
  key, derived from `SOLA_E2E_WEBHOOK_SECRET` exactly like `payment.SimulatorWebhookKey` (HMAC-SHA256 of
  `sola/payment-simulator/webhook/v1`) — used for the replay, re-notification and forgery checks;
* dev-only **time levers** through ops actions: `payments.expire_attempts {as_of}` (expires the demo tenant's attempts
  that are past their expiry at `as_of`) and `billing.run_dunning {tenant_id, as_of}` (the sweep for **one**
  workspace; never run it without `tenant_id` against a shared stack — it would renew, dun and suspend every
  workspace as of that time). Both are refused in production;
* the per-tenant flag `payments.provider.bkash.enabled` (`OpsTenantFlag`, previous override restored when the test
  ends) and the ops action `billing.set_plan`.

Billing scenarios sign up their **own** workspaces: a suspension never touches the demo tenant.

## 3. Data it leaves

Each run uses fresh identities (run id in names, random phones/external ids), so it is re-runnable without a reset.
It creates, in **Dhaka Threads**: E2E products (archived at the end), price events, orders, invoices and journal
entries, sandbox conversations, live sessions (ended), a play campaign (ended), a viewer API key (revoked), online
payment attempts (captured, refunded in part, failed, expired, cancelled), and draft orders that waited for a
payment. It creates **four new workspaces per run** (`e2e-…@e2e.sola.test`): `E2E Workspace <run>` (kill-switch
drills; the auto-opened draft incidents are deleted), `E2E AU Shop <run>` (Stripe Connect account, a card order),
`E2E BD Billing <run>` (paid `closer`, dunned and reactivated; its subscription dates lie a month ahead) and
`E2E AU Billing <run>` (card `closer`, cancelled at the period end). Nothing is deleted from the demo tenant.

The payment simulators keep their sessions **in memory**: after a sola-core restart, attempts opened before it are
unknown to the simulator (their TEST pages 404; the expiry job closes them). Each run opens its own, so the suite
is unaffected.

## 4. Reading a failure

Every assertion prints the request and response (method, URL, `Idempotency-Key`/signature, body, status, headers),
and a failing test also prints its last 12 exchanges on one line each, oldest first. Asynchronous checks say what
they waited for and show the last poll. Typical causes:

| Symptom | Look at |
|---|---|
| `timed out … waiting for` a status/derived record | the consumer: ops → events/dead letters (`GET /ops/v1/outbox/dead-letters`), `.sola-core.log` (`events: handler failed`) |
| a wait for dispatch never ends | `shield.auto_dispatch` off for the tenant — the suite books the parcel by hand after 5 s, so a hang points at shield |
| 429 on public routes | the per-IP public rate limit (burst 60/module) — only with a large `SOLA_E2E_RUSH` |
| `login … failed` | the demo seed is not loaded (`make seed`) or `SOLA_SEED_PASSWORD` differs |
| `not a simulator TEST page URL` | the stack is not in `SOLA_INTEGRATIONS_MODE=simulator` |
| a payment stays `requires_action` after approve / webhook `401` | `SOLA_E2E_WEBHOOK_SECRET` ≠ the stack's `SOLA_LINK_SECRET` (the simulator key is derived from it); payments → `GET /v1/payments/attempts/{id}` (webhook trail) |
| books never records a payment | `GET /ops/v1/outbox/dead-letters` for `books__online_payments` (e.g. `multi_currency_disabled`: a workspace whose books company is not in its own currency) |
| `400 validation_failed … as_of` / `tenant_id` not allowed on an ops action | the running binary predates the dev time levers: rebuild and restart sola-core |

## 5. Adding a scenario

One file per scenario in `services/core/e2e/`, `Test<Name>(t)` starting with `e := E2E(t)`. Create your own data
(`e.NewProduct`, `NewCustomer(name, lastDigit)`, `e.StaffLink`, `e.TenantB(t)`, `e.NewWorkspace(t, country, label)`
with `w.Product` / `w.Link`), drive it through public/tenant/ops APIs and signed hooks (`e.SignedHook`,
`e.CourierHook`, `e.SimHook`), pay through the TEST page (`e.OnlineSubmit`, `SimToken`, `e.SimPage`,
`e.SimComplete`, `e.PayLink`), wait for asynchronous effects with `e.Eventually` / `e.WaitAttempt` /
`e.WaitOnlineState` / `e.WaitSubscription` (never `sleep`), and assert on the other modules' APIs
(`e.VerifyBooksDelivered`, `e.BooksPayments`, `e.Entry`, `e.WaitContactStats`, `e.VerifyPulse`, `e.LedgerBalanced`).
Restore anything tenant-wide you change (`e.ShieldSettings`, `e.OpsTenantSettings`, `e.OpsTenantFlag` do); move
time only for your own workspace (`e.RunDunning(t, workspaceID, asOf)`). Payments helpers live in
`payments_fixtures_test.go`. Keep it black-box: no imports from `internal/`.
