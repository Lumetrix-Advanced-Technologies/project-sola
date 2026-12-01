# Runbook — End-to-end suite (`make e2e`)

> Status: **Living** · Owner: Platform (verification) · Created 2026-12-01
> Code: `services/core/e2e/` (Go, stdlib only, black-box over HTTP) · Target: `make e2e`

The E2E suite drives a **running** stack the way a customer (public checkout, play and advance-payment
pages), a merchant (tenant API), an operator (`/ops/v1`) and the providers (signed courier, telephony and wallet
callbacks) would, and asserts on the module under test **and** on the state other modules derived from it (books,
crm, pulse, shield, stock, live, play) through their own APIs. It exists to catch integration bugs that per-module
tests (fakes for every port) cannot see.

## 1. Run it

```bash
make up && make migrate && make seed      # once: infra + schema + demo tenant "Dhaka Threads"
make run                                  # sola-core on :8080 (role all: API + workers), sola-brain optional
make e2e                                  # whole suite, ~75 s (one live lock must expire: ~60 s of it)
make e2e E2E_RUN=TestRefusal              # one scenario (regex over test names)
```

`go test ./...` stays hermetic: the package skips itself unless `SOLA_E2E_BASE_URL` is set (`make e2e` sets it).

| Variable | Default | Meaning |
|---|---|---|
| `SOLA_E2E_BASE_URL` | — (skip) | sola-core base URL. Only local hosts (`localhost`, `127.0.0.1`, `*.localhost`, `*.test`) unless `SOLA_E2E_ALLOW_REMOTE=1` — the suite creates data, flips tenant settings and engages kill switches |
| `SOLA_E2E_PASSWORD` | `SOLA_SEED_PASSWORD`, else `sola-dev-password` | password of the seeded users (dev only) |
| `SOLA_E2E_OWNER_EMAIL` / `_ACCOUNTANT_EMAIL` / `_OPS_EMAIL` | `owner@dhakathreads.test` / `accounts@dhakathreads.test` / `ops@sola.local` | logins |
| `SOLA_E2E_WEBHOOK_SECRET` | `SOLA_LINK_SECRET`, else the `.env.example` value | HMAC key the simulator providers sign webhooks with (`X-Sola-Signature`) |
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
| `TestTenantIsolation` | a workspace signed up through the public form | none of Dhaka Threads' ids in ~30 list endpoints; searches, direct reads and cross-tenant writes refused |

Decision paths are forced only through shield's documented levers: the simulators' phone-digit rules
([integrations-simulator.md §3](integrations-simulator.md)) and, for the duration of one sub-test, the demo
tenant's `new_customer_policy` (+ `voice_quiet_hours` disabled so the call is placed at any hour). Every changed
setting is restored when the test ends, also when it fails.

## 3. Data it leaves

Each run uses fresh identities (run id in names, random phones/external ids), so it is re-runnable without a reset.
It creates, in **Dhaka Threads**: E2E products (archived at the end), price events, orders, invoices and journal
entries, sandbox conversations, live sessions (ended), a play campaign (ended), a viewer API key (revoked). It
creates **one new workspace per run** (`E2E Workspace <run>`, `e2e-…@e2e.sola.test`) and briefly engages and releases
kill switches there (the auto-opened draft incidents are deleted). Nothing is deleted from the demo tenant.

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

## 5. Adding a scenario

One file per scenario in `services/core/e2e/`, `Test<Name>(t)` starting with `e := E2E(t)`. Create your own data
(`e.NewProduct`, `NewCustomer(name, lastDigit)`, `e.StaffLink`, `e.TenantB(t)`), drive it through public/tenant/ops
APIs and signed hooks (`e.SignedHook`, `e.CourierHook`), wait for asynchronous effects with `e.Eventually` (never
`sleep`), and assert on the other modules' APIs (`e.VerifyBooksDelivered`, `e.WaitContactStats`, `e.VerifyPulse`,
`e.LedgerBalanced`). Restore anything tenant-wide you change (`e.ShieldSettings`, `e.OpsTenantSettings` do).
Keep it black-box: no imports from `internal/`.
