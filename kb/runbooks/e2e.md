# Runbook — End-to-end suite (`make e2e`)

> Status: **Living** · Owner: Platform (verification) · Created 2026-12-01 · Last reviewed 2026-12-03 (Bangladesh card contingency: SSLCommerz on the merchant's own store, Stripe for Sola's subscription, dormant by default)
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
make e2e                                  # whole suite, ~90 s (one live lock must expire: ~60 s of it)
make e2e E2E_RUN=TestRefusal              # one scenario (regex over test names)
make e2e E2E_RUN='TestPayments|TestBilling' # the payments and billing scenarios (ADR-0021), ~5 s
make e2e E2E_RUN='TestTax|TestAdvance|TestNagad' # tax per market, revenue, advance fee on payments, Nagad (~8 s)
make e2e E2E_RUN=TestBangladeshCardContingency  # the dormant card contingency, switched on for one workspace and back (~4 s)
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
| `TestQuoteToCash/{auto_approve,voice_confirm,advance_fee}` | Banglish chat with the closer agent (sandbox) → checkout link → public page + submit (Idempotency-Key, replay, resubmit) → shield decision → (call confirmed by the signed telephony webhook / advance paid on the payments rail — bKash TEST page, return chain `payment=paid`) → parcel → courier "delivered" webhook | price in the chat = stock's seasonal quote = page = order line; invalid phone not "noted"; shield what-if decision = real decision; assessment reasons; order paid/due; books invoice paid, entries balanced, COD on the courier receivable, trial balance + integrity; crm stats; pulse economics add up; conversation `ordered` |
| `TestRefusal` | approved COD order dispatched, courier reports "returned / refused" | order refused; credit note for the whole invoice; RTO loss = shield's return fee; COGS taken back; unit restocked; shield local history `rl=1`; **another merchant** sees the network outcome only as k-suppressed; crm `refused_count`; pulse loss |
| `TestLiveCommerce` (+`/expired_lock`) | live session featuring `A2`; comments `A2 2ta`, `#A2 x1`, `A২ ২টা`, a price question; checkout through a private link; staff release; session end; a 1-minute lock left to expire | parse (code, qty, Bangla digits); locks reserve stock with the TTL; private replies sent; the order adopts the reservation and the claim converts; releases/expiry free stock, dead links 404; the expired lock's reservation is `expired` (stock's TTL job) or `released` (live's expiry job — the two race at grace 0; reported) |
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
| `TestTaxAndRevenue/{bd_books_codes_are_bd_only,bd_invoice_vat_mushak,bd_invoice_paid_by_nagad,au_workspace_gst_only,ops_revenue_by_holder_account}` | test issuer BIN / ABN set in billing's **global** settings for the test (restored); the demo workspace's books; a fresh BD workspace buys `closer` by bKash, another by **Nagad**; a fresh AU workspace (public sign-up) ends its trial (`billing.set_plan free`) and buys `closer` by card; the operator reads `GET /ops/v1/billing/revenue` (JSON and `?format=csv`, filters `holder`, `account`) and `/tax-summary` over **exactly the window of the test** | books tax codes are the workspace country's only (BD: VAT…, AU: GST…) and the regime is the country's; creating another country's code (GST10 in BD, VAT15 in AU) → 422 `tax_country_locked`; the invoices carry the **configured** rule (`tax.rules.<CC>.domestic_code`, the regime's rate of that code, the `tax.price_basis` of the currency; tax = half-up of amount × rate / (10000 + rate) when inclusive), net + tax = total, the issuer's registration id (BIN / ABN) and title ("Tax Invoice" + form Mushak-6.3 / "Tax invoice"), the rate's cited source, and **never** `verified_by_adviser`; BD numbers `SOLA-BD-<fiscal year>-`, AU `SOLA-INT-<year>-`; the AU workspace sees neither bKash nor Nagad (payments `not_in_country_pack`, billing `pay_providers` = stripe, a wallet choice → 400) and its Stripe invoice (`tax_status provider`) carries GST 10 %; the revenue report reconciles **exactly** with the three invoices — accounts bKash · patiHash, Nagad · patiHash, Stripe · Lumetrix; holder patiHash = bKash + Nagad; currencies; detail rows; tax per holder × regime; `reconciliation.balanced`; the reporting total (USD) = Σ accounts converted at the FX table's newest rate on or before the end date (half away from zero), labelled a management view; the CSV has the same figures on every level; the tax summary per holder × code; not readable by a tenant user |
| `TestAdvanceFeeThroughPayments/{bkash_paid,voice_to_advance,decline_then_retry,expiry,cancel_refund,nagad_paid}` | demo tenant `new_customer_policy` advance (voice for one sub-test, then the merchant's override to `advance_fee`); the shopper opens the advance page and pays on the TEST page (bKash or **Nagad**), declines and retries, walks away (then ops `shield.expire_advances {order_id, as_of}`), or pays and the merchant cancels the order (`shield.auto_dispatch` off for that sub-test) | the advance is on the **payments rail** (not the deprecated wallet kind): page `rail payments`, providers `[bkash, nagad]`, Bangla disclosures; a payments attempt `advance_fee` for exactly the advance; the payer's return chain says `payment=paid`; order `advance_required` → `ready_for_dispatch`; books holds the advance **exactly once** (one inbound payment `attempt:<id>:captured:advance` from payments, Dr bKash wallet 1150 / Nagad wallet 1151, Cr customer advances 2310 — nothing from shield's own event), still once after dispatch and the invoice; sales `advance_paid_minor` once; decline → page shows `failure_code`, no open attempt, the retry is a new attempt (`failed`, `captured`); expiry before the deadline changes nothing, after it the open attempt is `cancelled` and `advance_fee_expired_action` applies (manual review, once; `cancel` → order cancelled, nothing booked); cancellation → attempt `refunded` in full, advance `refunded`, books one outbound refund Dr customer advances / Cr wallet; ledger balanced |
| `TestBangladeshCardContingency/{dormant_by_default,operator_switches,shopper_pays_by_card,advance_fee_by_card,refund_by_card,subscription_by_card,au_workspace_unaffected,restored}` | founders 2026-12-03 (D-585 / D-586 / D-587): **precondition** — the contingency is not engaged globally on the stack (the panel's `engaged`; the test stops with a message otherwise). The operator (`ops@sola.local`) switches, **for one fresh BD workspace only** (`E2E BD Card <run>`), `payments.provider.{bkash,nagad}.enabled`, `billing.provider.{bkash,nagad}.enabled` and `billing.suspend_on_nonpayment` **off** and `payments.bd_card_contingency` + `billing.bd_card_contingency` **on** (`PUT /ops/v1/flags/{key}` with `tenant_id`); the merchant connects its own SSLCommerz store and enables it; a shopper's card is declined, retried and paid on the TEST page; a risky COD order's advance is paid by card and the order then cancelled; a partial refund; the workspace buys `closer` by card after an operator ends its trial; an AU workspace gets both contingency switches on too; then every switch is put back and the scenario checks the result | **dormant**: every switch is a manifest flag with its documented default (contingencies off, kill flags on) and a description; payments / billing health `bd_card_contingency` false; Dhaka Threads: bKash + Nagad available, enabled, ready; `sslcommerz` listed unavailable `contingency_off` (methods `[card]`), enable / store credentials 422 `provider_unavailable` (`contingency_off`); its checkout page is `cod,online:bkash,online:nagad` and refuses `online:sslcommerz`; billing has no `card_contingency`, `pay_providers` bkash,nagad, no plan carries `card`; a card purchase by a BD workspace is 400 (D-508). **Switched on for one workspace**: bKash / Nagad `killed` (`provider_killed`), SSLCommerz offered but not enabled (`disabled_for_tenant`); the panel (`?tenant_id=`) shows each switch's effective value, the overrides, the pilot counts, the workspace's providers and subscription; every flag write and the panel read are audited; Dhaka Threads stays dormant. **Shopper side**: `base_url` 403 `setting_operator_only`, `store_passwd` never echoed (masked `•`); providers: SSLCommerz available, enabled, ready, not default, `refund_mode api`; checkout = `cod,online:sslcommerz` with the note "pay the shop directly … never reach Sola", the seller named (the workspace's name when the store set none), a wallet submit 400; one attempt `sslcommerz` / `order_prepayment` for the total; a forged IPN changes nothing; decline → `failed`, retry possible, COD fallback offered; a forged VALID form-POST return for the declined card captures nothing (`status=failed`); retry → approve → `captured`, card shown as brand / last four only, SSLCommerz's fee recorded, every notification unverified (a hint); the form-POST return lands on `status=captured`; order draft → pending_verification → ready_for_dispatch, shield `auto_approve` `PREPAID`; books: one capture (method card, `attempt:<id>:captured`) Dr 1155 / Cr 2310, the declined attempt not booked, the fee Dr 6310 / Cr 1155 at capture (1155 = total − fee), ledger balanced. **Advance**: the page offers only `sslcommerz` ("Card (Visa / Mastercard)", the shop paid directly, the seller disclosure names the workspace), a wallet 4xx/503; paid by card → order ready_for_dispatch, `advance_paid_minor`, books once `attempt:<id>:captured:advance` Dr 1155 / Cr 2310; cancelled → refund pending until `payments.reconcile_provider {provider: sslcommerz}` → attempt `refunded`, shield advance `refunded`, books one outbound refund Dr 2310 / Cr 1155. **Refund**: too much 422, partial **202** `pending` (nothing refunded yet; a second refund 409 `refund_in_progress`) → reconcile → `partially_refunded`, books Dr 2310 / Cr 1155, the order paid down / due up. **Subscription**: `card_contingency` offered (stripe, `bd_card_contingency_currency`, issuer `issuer_intl`, holder lumetrix, notice naming both issuers) while `pay_providers` stay the killed wallets (unusable); a wallet purchase 503 `payment_provider_unavailable`, no invoice; without tax details 422 `tax_review_required`; with business + BIN the Stripe TEST page (subscription, card price, no trial) → the subscription moves to rail stripe / provider_managed / USD / Lumetrix, notice `card_contingency_started`, return link `result=active`; one Sola invoice: `SOLA-INT-`, USD, account stripe, issuer Lumetrix, `tax_status provider`, AU_GST `tax.rules.AU.foreign_code` (GST_EXPORT) at the regime's rate (read from the AU workspace's books), buyer BD + BIN, the contingency tax warning, never adviser-verified; ops tenant billing in good standing, panel `on_card_rail`; the revenue report over the subscription step's window has exactly one account (stripe · lumetrix · USD) and nothing for patiHash. **AU**: no `sslcommerz` anywhere (absent, enable / credentials 422 `not_in_country_pack`, no store block, no gated pack), billing rail stripe / AUD without `card_contingency` or card prices, checkout without SSLCommerz. **Restored**: the BD workspace is dormant again (wallets back, `contingency_off`, checkout `cod,online:bkash,online:nagad`, store writes 422); the card payment started before the switch-off completes; money taken under the contingency stays refundable; the card subscription continues (`card_contingency.active`, `offered` false, reason `contingency_off`), a card plan change 503 `card_contingency_off`, cancel scheduled; no override of either workspace left; Dhaka Threads unchanged |
| `TestNagadCheckoutPrepayment` | demo tenant: a shopper pays a checkout order by **Nagad** (`online:nagad`) on Nagad's TEST page | providers: bKash (default) and Nagad available, enabled and ready; Nagad `refund_mode manual`; the page offers both wallets next to COD (the default); one attempt `order_prepayment` with provider nagad for the total; captured → order paid and confirmed; books one inbound payment `attempt:<id>:captured`, method nagad, Dr Nagad merchant wallet 1151 / Cr customer advances 2310; ledger balanced |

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
  that are past their expiry at `as_of`), `shield.expire_advances {order_id, as_of}` (applies
  `advance_fee_expired_action` to the unpaid advances past their deadline at `as_of`; added 2026-12-02 — the advance
  TTL is ≥ 1 h) and `billing.run_dunning {tenant_id, as_of}` (the sweep for **one** workspace; never run it without
  `tenant_id` against a shared stack — it would renew, dun and suspend every workspace as of that time). All are
  refused in production. `payments.reconcile_provider {provider}` (tenant-scoped, any environment) stands in for the
  5-minute reconcile job: it asks SSLCommerz (the simulator) for the status of pending refunds;
* per-tenant flags (`OpsTenantFlag`: `payments.provider.bkash.enabled`, `shield.auto_dispatch`, and for the card contingency
  `payments.provider.{bkash,nagad}.enabled`, `billing.provider.{bkash,nagad}.enabled`, `billing.suspend_on_nonpayment`,
  `payments.bd_card_contingency`, `billing.bd_card_contingency` — only ever for the scenario's own fresh workspaces; the previous tenant
  override — read from `GET /ops/v1/modules/{module}/flags?tenant_id=`, since `GET /ops/v1/flags/{key}` is the global
  view — is put back when the test ends) and the ops action `billing.set_plan`;
* billing's **global** settings (`OpsGlobalSettings`: the issuers' test `registration_id`; the previous global layer is
  put back, or removed when there was none) and the FX table: `EnsureFXRate` only **adds** a clearly labelled test rate
  (`source: E2E test rate (not a market rate)`) when no rate exists for a pair — an operator's rates are never
  overwritten, and the expected conversion is computed from whatever rate the table holds.

Tax expectations are read from the stack's own configuration (billing `tax.rules` and `tax.price_basis`, the
workspace's books tax regime), never hard-coded as a legal fact: the suite checks that the configured rule is applied
consistently, country-locked and labelled as unverified research — not that the rule is legally right
([`kb/legal/tax-per-market.md`](../legal/tax-per-market.md)). The revenue scenario reads the report over the window
[start of the test, now + 1 min): it assumes no other workspace is invoiced meanwhile (a shared stack running the
hourly sweep with due renewals would add rows — run it on a dev stack).

Billing scenarios sign up their **own** workspaces: a suspension never touches the demo tenant.

## 3. Data it leaves

Each run uses fresh identities (run id in names, random phones/external ids), so it is re-runnable without a reset.
It creates, in **Dhaka Threads**: E2E products (archived at the end), price events, orders, invoices and journal
entries, sandbox conversations, live sessions (ended), a play campaign (ended), a viewer API key (revoked), online
payment attempts (captured, refunded in part, failed, expired, cancelled — bKash and Nagad), advance fees (paid,
declined then paid, expired into manual review, refunded after a cancellation) and draft orders that waited for a
payment. It creates **nine new workspaces per run** (`e2e-…@e2e.sola.test`): `E2E Workspace <run>` (kill-switch
drills; the auto-opened draft incidents are deleted), `E2E AU Shop <run>` (Stripe Connect account, a card order),
`E2E BD Billing <run>` (paid `closer`, dunned and reactivated; its subscription dates lie a month ahead),
`E2E AU Billing <run>` (card `closer`, cancelled at the period end), `E2E BD Tax <run>` (closer paid by bKash),
`E2E BD Nagad <run>` (closer paid by Nagad), `E2E AU Tax <run>` (closer by card, GST), `E2E BD Card <run>` (an SSLCommerz
store, card orders paid / refunded in part, an advance paid by card and refunded, its Sola subscription on the **card rail**:
closer by card in USD through Lumetrix, cancellation scheduled for the period end — the simulator never ends it, so the ops
panel's `card_rail_workspaces` and the USD MRR grow by one per run) and `E2E AU Unaffected <run>` (a product and a checkout
link). Their Sola invoices appear in the operator's revenue report (bKash · patiHash, Nagad · patiHash, Stripe · Lumetrix
in AUD and in USD). No flag override of the contingency scenario is left behind (it checks so). If no FX rate existed, the
FX table keeps the labelled E2E test rate. Nothing is deleted from the demo tenant.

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
| `TestInventoryConcurrency` buyers all time out after 60 s (`503 canceled`, `db: begin: context canceled`) | a second pool connection taken while a request holds one (the pool deadlocks under load): code reading a platform table inside a transaction must read through it (`db.Ambient`; settings, flags and `Tenancy.GetTenant` do — 2026-12-02) |
| a kill switch / setting "does not take effect" right after the ops write | the per-process settings / flags caches: a read that overlapped the write must not be cached (generation check, 2026-12-02); other processes converge within the TTL — the suite waits with `Eventually` |
| the revenue report has more invoices than the test made | another workspace was invoiced inside the test window (a sweep on a shared stack): rerun on a dev stack |
| `the issuer's registration id is reported missing` | billing's global settings were not applied (ops `PATCH /ops/v1/modules/billing/settings` refused: see the problem) |
| `the Bangladesh contingency is engaged globally on this stack` | an operator switched a contingency (or a wallet kill flag) on globally: the scenario asserts the dormant defaults — switch it back or use a dev stack |
| `settlement accounts with revenue in the window: got N` (card contingency) | another workspace was invoiced during the subscription step (a sweep, another run on the same stack) |
| a card refund stays `pending` | the reconcile action did not reach SSLCommerz (the simulator): `GET /v1/payments/attempts/{id}` → `refunds`; the simulator keeps refunds in memory, so a sola-core restart between the refund and the reconcile loses it |

## 5. Adding a scenario

One file per scenario in `services/core/e2e/`, `Test<Name>(t)` starting with `e := E2E(t)`. Create your own data
(`e.NewProduct`, `NewCustomer(name, lastDigit)`, `e.StaffLink`, `e.TenantB(t)`, `e.NewWorkspace(t, country, label)`
with `w.Product` / `w.Link`), drive it through public/tenant/ops APIs and signed hooks (`e.SignedHook`,
`e.CourierHook`, `e.SimHook`), pay through the TEST page (`e.OnlineSubmit`, `SimToken`, `e.SimPage`,
`e.SimComplete`, `e.PayLink`), wait for asynchronous effects with `e.Eventually` / `e.WaitAttempt` /
`e.WaitOnlineState` / `e.WaitSubscription` (never `sleep`), and assert on the other modules' APIs
(`e.VerifyBooksDelivered`, `e.BooksPayments`, `e.Entry`, `e.WaitContactStats`, `e.VerifyPulse`, `e.LedgerBalanced`).
Restore anything tenant-wide you change (`e.ShieldSettings`, `e.OpsTenantSettings`, `e.OpsTenantFlag` do); move
time only for your own workspace (`e.RunDunning(t, workspaceID, asOf)`) or order (`shield.expire_advances` with
`order_id`). Payments helpers live in `payments_fixtures_test.go`; tax, FX, CSV and plan-purchase helpers
(`e.OpsGlobalSettings`, `e.EffectiveSettings`, `ExpectedTax`, `e.EnsureFXRate`, `Convert`, `CSVRows`, `e.BuyPlanBD`) in
`tax_fixtures_test.go`; advance-fee helpers (`e.newAdvanceOrder`, `e.payAdvanceOnline`, `e.followReturn`,
`e.verifyAdvanceBookedOnce`) in `advance_payments_test.go`; contingency helpers (`e.waitProviders`, `optionMethods`,
`entryByCode`, `trialNet`, `e.verifyDormantShopperSide`, `e.verifyNoCardSubscription`) in `card_contingency_test.go`, and
`e.LedgerBalancedFor(t, client)` checks any workspace's books. A flag switched with `OpsTenantFlag` registers its restore on
the `t` it is given: switch flags in the test's top level, not inside a sub-test whose end would restore them early.
Keep it black-box: no imports from `internal/`.
