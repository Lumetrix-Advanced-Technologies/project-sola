# Onboarding — Codebase tour

> Status: **Living** · Owner: Platform · Created 2026-12-18 · Last reviewed 2026-12-19 · Part of the onboarding path
> ([start here](README.md)) · Binding rules: [architecture contract](../architecture/00-architecture-contract.md) ·
> Practical module guide: [`services/core/README.md`](../../services/core/README.md)
> Pointers name a file and a symbol (a function, type, constant, route or comment), which `grep -n` finds; only
> migration files get line numbers, because an applied migration never changes. Checked on 2026-12-18 against the
> committed `feat/alpha` (89cfc4e) and the working tree of the fix round open that day; the script in §9 re-checks the
> walk of §5.

This page is the map you wish you had on your first day. It walks the repository in the order you will meet it: the
folders, one real module file by file, the platform pieces every module leans on, one shopper order from the browser to
the database and back to the console, the web side, and where the tests live. It links to the detailed document for
every topic and copies none of them. When this page and a linked document disagree, the linked document wins: fix
this page. The rules themselves are in [start here](README.md) §5; §8 below only shows where each one lives in the code.

To follow along, have the stack running as in [set up your machine](setup.md) §3 to §8.

Contents (day one: §1 to §5; first week: §6 to §9): 1 The repository map · 2 The modules · 3 How one module is built
(crm) · 4 Platform pieces a module relies on · 5 One request end to end · 6 The web side · 7 Where the tests are ·
8 The rules, in the code · 9 Next

---

## 1. The repository map

| Path | What it is | Read next |
|---|---|---|
| `services/core/` | `owletly-core`: the Go modular monolith, one binary for the HTTP API (:8080) and the workers. Go module `github.com/patihash/owletly/core` | [`services/core/README.md`](../../services/core/README.md), [contract](../architecture/00-architecture-contract.md) §2 and §4 |
| `services/core/cmd/owletly-core/` | The server. `--role` picks `all` (dev default), `api` or `worker` | [local-dev](../runbooks/local-dev.md) §6 |
| `services/core/cmd/owletly/` | The CLI: `migrate up`, `migrate status`, `migrate verify`, `seed`, `modules`, `outbox status`, `jobs list` and the operator commands. It never serves :8080 (BUG-0569) | `go run ./cmd/owletly --help` |
| `services/core/internal/platform/` | The kernel every module uses: `app` (wiring), `db`, `httpx`, `events`, `jobs`, `settings`, `flags`, `audit`, `module`, `ports`, `tenancy`, `vault`, `money`, `ids`, `clock`, `countrypack`, `taxpack`, `migrate`, `seed`, `testkit` and more | §4 below |
| `services/core/internal/contracts/` | Cross-module ports (Go interfaces) and shared types. The first line of each file names the module that owns it | [contract](../architecture/00-architecture-contract.md) §7 |
| `services/core/internal/integrations/<kind>/` | Outside systems behind ports: `courier`, `wallet`, `payment`, `telephony`, `channel`, `ads`, `commerce`, `messaging`, `brain`, `metaapi`, plus `ikit` helpers and `hub.go` | §4.8 below |
| `services/core/internal/modules/<id>/` | One directory per module, each with its own Postgres schema | §2 and §3 below |
| `services/core/internal/modules/all/all.go` | The only shared registration file: one line per module | [contract](../architecture/00-architecture-contract.md) §4 |
| `services/core/e2e/` | The black-box end-to-end suite, run against a running stack | [e2e runbook](../runbooks/e2e.md) |
| `services/brain/` | `owletly-brain`: Python FastAPI (:8090) for language understanding, replies, embeddings and voice scripts | [`services/brain/README.md`](../../services/brain/README.md), [AI architecture](../architecture/ai.md) |
| `apps/console/` | The merchant console (:5173): every product the business owner uses | §6 below |
| `apps/ops/` | Owletly ops (:5174): the operations control plane for platform operators | §6 below |
| `apps/checkout/` | The public shopper pages (:5175): checkout, order status, try-on, play, the payment simulator's TEST page | §6 below |
| `apps/site/` | The public website (:5176, `npm run dev:site`) | [web hosting](../runbooks/web-hosting.md) |
| `apps/demo/` | The shareable demo: the site and the three apps as one static site answering from recordings | [`apps/demo/README.md`](../../apps/demo/README.md), [demo runbook](../runbooks/demo.md) |
| `packages/sdk/` | `@owletly/sdk`: the typed TypeScript client for `owletly-core`, one file per module | §6.1 below |
| `packages/ui/` | `@owletly/ui`: the React design system on the brand tokens | §6.2 below |
| `deploy/` | Production and its local rehearsal, monitoring included (`prod/`), web hosting configs and security headers (`web/`), the self-hosted AI models (`ai/`), mail (`mail/`), SMS (`sms/`), the optional outside watcher (`watch/`) | [deploy runbook](../runbooks/deploy.md) |
| `integrations/apps/` | Scaffolds of the official Zapier, Make and n8n apps (nothing submitted) | [`integrations/apps/README.md`](../../integrations/apps/README.md) |
| `kb/` | This knowledge base: ADRs, architecture, runbooks, the logbook, product. Served read-only in Owletly ops | [KB index](../README.md) |
| `brand/` | Source art, generated logos and `tokens.json` | [brand guidelines](../brand/brand-guidelines.md) |
| `Makefile`, `docker-compose.yml`, `.env.example`, `package.json` | Developer tasks, the dev infrastructure (Postgres with pgvector, Redis, NATS), every `OWLETLY_*` variable with dev values, the npm workspaces | `make help` |
| `.github/workflows/ci.yml` | What CI runs on every push: Go, Python, TypeScript and the deploy configuration jobs | §7 below |

Look around from the repository root:

```bash
make help                                    # every make target, one line each
cd services/core
go run ./cmd/owletly modules                 # registered modules: product, tier, version, dependencies, capabilities
ls internal/modules internal/platform internal/contracts internal/integrations
```

The runtime picture (who calls whom, which ports): [overview](../architecture/overview.md) §2, §3 and §10.1.

## 2. The modules

Every module is registered by one line in `services/core/internal/modules/all/all.go` (18 on 2026-12-18). The
registry sorts them by `DependsOn` (`internal/platform/module/registry.go`), so the order in `all.go` only breaks ties.
Each module id belongs to a brand product ([contract](../architecture/00-architecture-contract.md) §1):

* **Owletly** (the parent and platform): `identity`, `ops`, `payments`, `billing`, `connect`, `notify`
* **owlERP**: `books`, `stock`, `shield`, `pulse`
* **owlKEEPER**: `crm`, `sales`, `closer`, `checkout`, `play`
* **owlLIVE**: `live` · **owlEDU**: `edu` · **owlXR**: `try`

The authoritative table (product, tier, version, dependencies, counts of permissions, settings, flags, actions and
events) is [overview](../architecture/overview.md) §10.2, checked against the manifests by a test; the dependency
graph is [overview](../architecture/overview.md) §4. Each module has its own document,
`kb/architecture/modules/<id>.md`, written to the template in [`modules/README.md`](../architecture/modules/README.md).
Who calls which port: [overview](../architecture/overview.md) §10.3.

## 3. How one module is built: crm, file by file

`crm` is a good first read: it is mid-sized (about 10,000 lines including tests), it uses most of what a module can
have (routes, event subscriptions, ops actions, a health check, a job, two ports and a seeder; no public routes or
webhooks), and other modules use it through a port and through events. Its document is
[`modules/crm.md`](../architecture/modules/crm.md). Paths below are relative to
`services/core/internal/modules/crm/`.

| File | What it holds | Look at |
|---|---|---|
| `module.go` | `New()`; the **manifest** (id, product, tier, `DependsOn`, permissions, settings JSON Schema with defaults, flags, ops actions, published and consumed events, metrics); `Init` (builds the service, registers the job, provides the ports); the optional capabilities `Routes`, `Subscriptions`, `RunAction`, `Health` | `Manifest`, `Init`, `RunAction`, `Health` |
| `domain.go` | Constants and invariants: the module id, permission keys, event types it publishes and consumes, job kinds, domain rules | `ModuleID`, `PermRead`, `EventContactCreated`, `EvSalesOrderAll`, `jobStaleDeal` |
| `types.go` | The API and domain types | |
| `migrations/0001_schema.sql` | `CREATE SCHEMA crm`, nothing else | the comment on top states the rules |
| `migrations/0002_init.sql` | The tables. Each has `tenant_id uuid NOT NULL` right after `id` and is enrolled with `SELECT platform.enable_tenant_rls('crm.<table>')`. Money is `ltv_minor bigint` plus `currency char(3)`; phones are kept with `phone_hmac` | `crm.contacts` at line 9, its RLS at line 64 |
| `migrations/0003_order_refunds.sql` | A later change: a new file, never an edit of an applied one | |
| `store.go`, `store_activity.go`, `store_pipeline.go` | SQL only. Every function takes the caller's `pgx.Tx`, so RLS already limits the rows to one tenant | `insertContact` |
| `service.go` | The use cases. Settings are read with `s.d.Settings.Decode`, the clock is `s.d.Clock`, writes happen inside `s.d.DB.InTenantTx`, and events go to the outbox with `s.d.Bus.PublishTx` in the same transaction | `Settings`, `defaultSettings`, `publish`, `insertNew`, `CreateContact` |
| `query.go` | Read paths (lists, tag counts, summary) | `ListContacts` |
| `deals.go`, `activities.go`, `segments.go`, `segment_service.go` | The other aggregates: pipeline and deals, activities and tasks, rule-based segments | |
| `http.go` | Routes under `/v1/crm`: each one guarded by `httpx.Require(<permission>)`; handlers return `error`, which `httpx.H` renders as `application/problem+json` | `routes` |
| `port.go` | crm's implementation of `contracts.Contacts` (the port file is `internal/contracts/contacts.go`, "Owned by module crm") | `UpsertByPhone` |
| `channel_erasure.go` | `contracts.ChannelContactErasure`, a second port, used by connect | |
| `events.go` | The subscriptions (durable consumers named `crm__<name>`, for example `crm__order_stats`) and their handlers. Every handler is idempotent: delivery is at least once | `subscriptions`, `order_stats`, `onOrderEvent` |
| Jobs | crm has no `jobs.go`: `Init` registers `crm.deal_stale_check` (`d.Jobs.Register(jobStaleDeal, …)` in `module.go`), `deals.go` enqueues it with `EnqueueTx` inside the deal's transaction, and `staleCheck` (`deals.go`) runs it | [jobs runbook](../runbooks/jobs.md) §7 |
| `seed.go` | Demo data for the tenant `dhaka-threads` (`owletly seed`, development only). Ids are deterministic (UUIDv5 from `SeedNamespace`), so a re-run changes nothing | `Seed` |
| `domain_test.go` | Pure unit tests, no database: the manifest is valid and its defaults pass its schema, merges are commutative, the segment SQL compiler is parameterised | `TestManifestIsValidAndDefaultsSatisfySchema` |
| `helpers_test.go` | `newEnv` is `testkit.New(t, crm.New())`: a throw-away database, migrations, `Deps`, `Init`, the router and a tenant | |
| `*_integration_test.go` | HTTP and port tests against that database: CRUD and tenant isolation, port upserts and dedupe, consumed events, a concurrent upsert race | `TestContactsCRUDSearchAndIsolation` (`contacts_integration_test.go`) |

How a larger module differs, using `sales` (same folder layout, about 13,500 lines):

* `settings.go` holds the `Settings` struct, whose field tags give its JSON Schema and defaults (§4.5); `jobs.go`
  holds the stale-order sweep
  (`scheduleSweep`, `runSweepJob`).
* `transitions.go` is the order state machine ([`modules/sales.md`](../architecture/modules/sales.md) §3.1);
  `pricing.go` is pure and has its own `pricing_test.go`.
* `Init` (`module.go`) provides several ports: `Orders`, `OrderRedaction`, `MarketplaceOrderReducer` and others.

Run one module's tests (the integration tests need Postgres from `make up`; without the variable they skip):

```bash
cd services/core
export OWLETLY_TEST_DATABASE_URL='postgres://owletly:owletly@localhost:55432/postgres?sslmode=disable'
go test -p 2 ./internal/modules/crm/...
OWLETLY_TEST_VERBOSE=1 go test -p 2 -run TestContactsCRUDSearchAndIsolation ./internal/modules/crm/
```

`OWLETLY_TEST_KEEP_DB=1` keeps the throw-away database for inspection. Writing your own module or a new file in one:
"How to build a module" in [`services/core/README.md`](../../services/core/README.md#how-to-build-a-module) walks an
example module through the same files, and its §7 is the checklist before you push.

## 4. Platform pieces a module relies on

Paths below are relative to `services/core/internal/`. `Init` receives a `module.Deps` (`Deps` in
`platform/module/deps.go`): `DB`, `Bus`, `Jobs`, `Settings`, `Flags`, `Audit`, `Ports`, `Integr`, `Cache`, `Log`,
`Clock`, `Config`, `Metrics` and `Vault`. `Deps.Platform` is meant for the platform-tier modules only (its comment
says so); a few other modules still reach into it, for example for a tenant's name or time zone, but new code asks the
`contracts.Workspace` port instead.

Start-up: `InitModules` (`platform/app/deps.go`) calls each `Init` in dependency order and registers each module's
subscriptions with the relay; `NewHandler` (`platform/app/app.go`) mounts the routes; `RunWorker` (same file) runs the
relay, the job workers and every module's `Start` loop.

### 4.1 Tenancy and row-level security

| Piece | Where |
|---|---|
| `platform.enable_tenant_rls(table)`: enables and **forces** RLS, policy `tenant_isolation` on `app.tenant_id` | `platform/migrations/0001_platform.sql`, line 29 |
| The runtime pool runs `SET ROLE owletly_app` (no superuser, no BYPASSRLS) on every connection, so RLS really applies | `platform/db/db.go`, the `AfterConnect` hook in `Open` |
| `InTenantTx` sets `app.tenant_id` for one transaction; a query outside it sees zero rows | `platform/db/db.go`, `InTenantTx` |
| `InPlatformTx` bypasses RLS: ops and platform code only | `platform/db/db.go`, `InPlatformTx` |
| `db.WithTx(ctx, tx)` lets a port call join the caller's transaction instead of opening a second one | `platform/db/db.go`, `WithTx` |
| The tenant comes from the credential, never the URL or body: `httpx.TenantID(ctx)` in a handler | `platform/httpx/principal.go`, `TenantID` |

Read: [ADR-0003](../adr/0003-postgres-schema-per-module-forced-rls.md), [security](../architecture/security.md) §3.3
and §3.4, [data model](../architecture/data-model.md) §3, [migrations runbook](../runbooks/migrations.md) §3.

### 4.2 Ports instead of imports

A module provides a port in `Init` with `ports.ProvideAs[contracts.X](d.Ports, id, impl)` and another module resolves it
**at call time** with `ports.Get[contracts.X](d.Ports)` (both in `platform/ports/ports.go`), because the provider may
initialise later or be switched off. A provider's mutating port methods first call `d.RefuseIfKilled`
(`platform/module/deps.go`), as `CreateOrderWith` in `modules/sales/port.go` does. Check that no module imports
another (this prints nothing today):

```bash
cd services/core
grep -rn '"github.com/patihash/owletly/core/internal/modules/' internal/modules --include=*.go \
  | grep -v '_test.go' | grep -v '^internal/modules/all/'
```

Read: [contract](../architecture/00-architecture-contract.md) §4 rule 1 and §7, [ADR-0002](../adr/0002-go-modular-monolith.md),
[overview](../architecture/overview.md) §10.3.

### 4.3 Events: outbox, relay, NATS, inbox

1. A module writes the event to `platform.outbox` with `Bus.PublishTx` **inside its business transaction**
   (`PublishTx` in `platform/events/events.go`), so the event exists if and only if the write commits. Types are
   `<module>.<entity>.<past_tense_verb>`.
2. The relay in the worker role (`platform/events/relay.go`, `Run`) claims unpublished rows and either publishes them
   to JetStream stream `OWLETLY` (`publishNATS`, when `OWLETLY_NATS_URL` is set) or calls the handlers in process
   (`dispatchInProcess`, when it is empty).
3. Each subscription is a durable consumer `<module>__<name>`. `platform.inbox` records what each consumer has
   processed (`inboxSeen`), but handlers must still be idempotent. `events.Permanent(err)` dead-letters at once; other
   errors retry with backoff and dead-letter after the last attempt (8 by default, `DefaultMaxAttempts`); a
   `module_killed` error pauses the delivery until the switch is released.

Read: [ADR-0005](../adr/0005-transactional-outbox-nats-jetstream.md), [outbox runbook](../runbooks/outbox-and-events.md)
§1, [event catalog](../architecture/event-catalog.md) §1, §2 and §7 (adding an event).

### 4.4 Jobs

`platform.jobs` is a Postgres `SKIP LOCKED` queue, no extra broker. In `platform/jobs/jobs.go`: register a kind in
`Init` with `d.Jobs.Register`, schedule a periodic one with `d.Jobs.Every`, enqueue inside your transaction with
`EnqueueTx`. Return `jobs.Permanent(err)` to stop retrying, `jobs.RetryAfter(err, d)` to choose the delay.
Read: [ADR-0006](../adr/0006-postgres-skip-locked-job-queue.md), [jobs runbook](../runbooks/jobs.md).

### 4.5 Settings, flags and audit

`d.Settings.Decode(ctx, tenantID, id, &cfg)` (`platform/settings/settings.go`) gives defaults, then the global value,
then the tenant's value. A module declares each setting once, as a field of its `Settings` struct: the json tag is the
key, the Go type the schema type, and the field's other tags its limits, description and default
(``MaxCartLines int `json:"max_cart_lines" min:"1" max:"100" default:"30" doc:"…"` ``); `module.SettingsOf[Settings]()`
in the manifest turns them into the JSON Schema and the defaults (`platform/settings/describe.go`, whose comment lists
the tags; [compaction](../architecture/compaction.md) §8.4).
`d.Flags.Enabled(ctx, tenantID, key)` (`platform/flags/flags.go`). `d.Audit.Record(ctx, tx, entry)`
(`platform/audit/audit.go`) writes the audit row in the same transaction. All three are declared in the manifest,
which is what lets Owletly ops edit them without module-specific code.

### 4.6 The ops control plane and kill switches

* The `ops` module's routes are mounted at `/ops/v1` for platform administrators only (`modules/ops/http.go`: the
  routes `/modules`, `/modules/{id}/settings`, `/modules/{id}/actions/{key}` and `/modules/{id}/kill-switch`).
* `ops`'s `Guard.Check` (`modules/ops/guard.go`) decides, in order: maintenance, kill switch, tenant status, module
  enablement. The router applies it to `/v1/<id>` as `ModuleGuard` (403 `module_disabled`, 503 `module_killed`) and to
  `/public` and `/hooks` as `KillGuard`, which can only check the global switch because the tenant is not known yet
  (both in `platform/httpx/middleware.go`).
* So a public route that finds its tenant itself (a signed link, a webhook) calls `httpx.CheckModuleFor` (same
  file), as checkout's `resolve` does (`modules/checkout/public.go`).
* `apps/ops` renders every module's settings, flags, actions, kill switch and health from its manifest
  (`apps/ops/src/panels/`).

Read: [ADR-0014](../adr/0014-manifest-driven-ops-control-plane.md), [contract](../architecture/00-architecture-contract.md)
§11, [kill-switch runbook](../runbooks/kill-switch.md), [`modules/ops.md`](../architecture/modules/ops.md).

### 4.7 The vault

Third-party tokens and secrets are sealed before they are stored: `d.Vault.Seal(tenantID, purpose, plaintext)` and
`Open` (`platform/vault/vault.go`), AES-256-GCM, bound to the tenant and the purpose, with the key in
`OWLETLY_VAULT_KEY`. A sealed value is never logged, returned to a client or put in an event. Read:
[contract](../architecture/00-architecture-contract.md) §8, [security](../architecture/security.md),
[accounts and secrets](../runbooks/accounts-and-secrets.md).

### 4.8 Integrations and their simulators

Each kind in `integrations/<kind>/` has a `provider.go` (the interface), a `simulator.go` and the live adapters.
Modules ask the hub (`integrations/hub.go`: `Courier`, `Payment`, `Commerce`, `Brain`), which hands out the simulator
unless `OWLETLY_INTEGRATIONS_MODE=live`. Keep `simulator` in development. Simulator outcomes are deterministic, keyed
by the last digit of the phone (0 to 6 the happy path, 7 to 9 failures and risky customers); payment simulators serve
a TEST page at `<OWLETLY_PUBLIC_BASE_URL>/pay/sim/<token>`. Webhooks are verified before they are parsed. Read:
[ADR-0012](../adr/0012-integration-ports-and-simulators.md), [simulator runbook](../runbooks/integrations-simulator.md)
§3, [integrations](../architecture/integrations/README.md).

### 4.9 The brain

`owletly-brain` (`services/brain/src/owletly_brain/main.py`) serves `/v1/understand`, `/v1/reply`, `/v1/embed`,
`/v1/voice/script`, `/v1/stt` and `/v1/tts`. Core calls it through `integrations/brain/client.go`, which falls back to
the local deterministic `Heuristic` (`integrations/brain/heuristic.go`) when `OWLETLY_BRAIN_URL` is empty or the
brain is down, so the stack works offline. The model never states a price or stock level it was not given as a fact.
Read: [ADR-0011](../adr/0011-owletly-brain-ai-service.md), [AI architecture](../architecture/ai.md),
[AI models runbook](../runbooks/ai-models.md).

### 4.10 Small helpers you will use every day

| Helper | Where | Rule |
|---|---|---|
| `money.Amount{Minor, Currency}` | `platform/money/money.go`, `Amount` | Integer minor units, never floats ([ADR-0007](../adr/0007-money-integer-minor-units.md)) |
| `contracts.NormalizePhone`, `contracts.PhoneHMAC` | `contracts/phone.go` | E.164 phones; cross-tenant keys use the HMAC, never the phone ([ADR-0010](../adr/0010-phone-pseudonymisation-hmac.md)) |
| `ids.New()` | `platform/ids` | UUIDv7 primary keys, generated in Go |
| `d.Clock.Now()` | `platform/clock` | Never `time.Now()` in domain code: tests drive a fixed clock |
| `apperr.Invalid`, `apperr.Unprocessable`, `apperr.Conflict`, … | `platform/apperr` | Stable snake_case codes, rendered as RFC 9457 problems |
| `httpx.Decode`, `httpx.H`, `httpx.Require` | `platform/httpx/respond.go` (`Decode`, `H`), `platform/httpx/middleware.go` (`Require`) | Unknown JSON fields are a 400; every route names its permission |

## 5. One request end to end: a shopper places an order

The order a shopper places on a checkout link is the spine of the product. The full business flow, from the chat to
the courier and the ledger, is the sequence diagram in [overview](../architecture/overview.md) §6.1; here is the code
path of the one HTTP request in the middle of it. Paths in steps 5 to 20 are relative to `services/core/internal/`.

**Try it first.** With core, the console and the checkout app running, sign in to the console at
`http://localhost:5173` as `owner@dhakathreads.test` (development only; password in [local-dev](../runbooks/local-dev.md)
§7), open **Checkout links**, press **New link**, choose **Order link**, put a product in the cart, press
**Create link** and open the link: it points at `http://localhost:5175/o/<token>`. Fill in a phone ending in 0 to 6
and place the order with cash on delivery. (The [start here](README.md) plan places a similar order through the API
and pays by the bKash simulator: that takes the pay-first branch, `placeOnline` in `modules/checkout/online.go`,
instead of `place`.)

```mermaid
sequenceDiagram
    autonumber
    actor S as Shopper
    participant P as apps/checkout
    participant R as core router
    participant CK as checkout module
    participant CR as crm (Contacts port)
    participant SA as sales (Orders port)
    participant ST as stock (Inventory port)
    participant OB as platform.outbox
    participant RL as relay (worker role)
    participant SH as shield
    S->>P: submit the form on /o/token
    P->>R: POST /public/v1/checkout/links/token/submit with an Idempotency-Key
    R->>CK: rate limit, kill guard, idempotency, then publicSubmit
    CK->>CR: UpsertByPhone (its own transaction)
    CK->>SA: CreateOrderWith inside the checkout transaction
    SA->>ST: Reserve the stock (same transaction)
    SA->>OB: sales.order.created, then sales.order.pending_verification
    CK->>OB: checkout.submission.received, checkout.link.completed
    CK-->>P: 201 with the order number and a status token
    RL->>OB: claim the unpublished rows after the commit
    RL->>SH: deliver to shield__assess_order
    SH->>SA: move the order on (ready, voice call or advance fee)
```

### 5.1 In the browser

1. `apps/checkout/src/lib/route.ts` matches `/o/<token>` (the `'order'` route) and shows the checkout form.
2. `apps/checkout/src/checkout/CheckoutForm.tsx`: `onSubmit` validates, builds the request and keeps **one idempotency
   key per intent** (the comment "One key per intent"), so a double tap or a retry never makes two orders; the
   `submit` mutation (`useOwletlyMutation`) calls the SDK.
3. `packages/sdk/src/modules/checkout.ts`: `checkout.submit` posts to `/public/v1/checkout/links/{token}/submit` with
   `Idempotency-Key` and no credentials.
4. In development Vite proxies `/public` to :8080 (the proxy list in `apps/checkout/vite.config.ts`).

### 5.2 Into core

5. `platform/httpx/router.go` mounts `/public/v1/checkout` (the `"/public/v1/"+id` route) behind a per-IP rate limit,
   `KillGuard` and the idempotency middleware (`Idempotency` in `platform/httpx/idempotency.go`). No authentication:
   the signed token is the credential.
6. `modules/checkout/http.go` routes `/links/{token}/submit` to `publicSubmit`, which decodes the body and calls the
   service.
7. `modules/checkout/public_submit.go`, `Submit`: resolves and verifies the signed token (`resolve` in `public.go`,
   which also calls `CheckModuleFor`), applies the per-link rate limit, normalises the customer's details and finds or
   creates the contact through crm's port (`resolveContact`, which calls `UpsertByPhone` in its own transaction).
8. `Submit` then opens **one** `InTenantTx` and puts it in the context with `db.WithTx` (the comment "sales joins this
   transaction"), so that sales and stock join it: the order exists if and only if the link is marked used.
9. `place` (same file) calls the `contracts.Orders` port: `orders.CreateOrderWith`.

### 5.3 Through sales and stock (same transaction)

10. `modules/sales/port.go`, `CreateOrderWith`: refuses if sales is killed (`RefuseIfKilled`), then calls the service.
11. `modules/sales/service.go`, `create`: prices the order from the catalogue, then inside `InTenantTx` (which joins
    the checkout transaction) allocates the order number, inserts the order and its lines, writes
    **`sales.order.created`** to the outbox (`EventOrderCreated`) with its audit row, enqueues the stale-order sweep
    job (`scheduleSweep`) and, because the shopper submitted, confirms the draft (`confirmTx`).
12. `confirmTx` (`modules/sales/confirm.go`) reserves the stock through stock's `contracts.Inventory` port (`reserve`; stock writes
    **`stock.reservation.created`**, unless the link already holds a stock lock) and moves the order to
    `pending_verification` (`applyTransition`).
13. `modules/sales/transitions.go`, `applyTransition`: checks the state machine and writes
    **`sales.order.pending_verification`** through `publishOrderEvent` (`modules/sales/events.go`, which calls
    `Bus.PublishTx`).

### 5.4 Back in checkout, then the response

14. Still in the same transaction, `Submit` records the submission, marks the link used, issues the order-status link
    (`issueTx` in `modules/checkout/service.go`, which writes **`checkout.link.issued`**), writes
    **`checkout.submission.received`** and **`checkout.link.completed`** (`EventSubmissionReceived`,
    `EventLinkCompleted`) and the audit row `checkout.link.submitted`. Then the transaction commits.
15. The handler answers `201 Created` with the order number, the status token and the totals; the page shows the
    status screen.

### 5.5 After the commit: the events

16. The relay (`platform/events/relay.go`) ships the new outbox rows to NATS or calls the handlers in process (§4.3).
17. **shield** consumes `sales.order.pending_verification` as `shield__assess_order` (the `assess_order`
    subscription in `modules/shield/module.go`, handler `onPendingVerification` in `modules/shield/events.go`): it
    scores the order and, depending on the decision, moves it on through the `Orders` port, for example to
    `ready_for_dispatch`, `voice_confirming` or `advance_required`. When shield is not there or is switched off for the
    workspace, or the sales setting `verification_mode` is `auto_approve`, sales approves the order itself in step 12
    (`autoApprove` in `modules/sales/confirm.go`).
18. **crm** consumes every `sales.order.*` as `crm__order_stats` (the `order_stats` subscription and `onOrderEvent` in
    `modules/crm/events.go`): contact statistics, lifecycle and the timeline. live, play, closer and pulse consume the
    same event; the full list is the `sales.order.pending_verification` row in the
    [event catalog](../architecture/event-catalog.md) §3.

### 5.6 In the console

19. The console's sales area (`apps/console/src/modules/sales/routes.tsx`) lists orders in `pages/Orders.tsx` with
    `sales.listOrders` (`packages/sdk/src/modules/sales.ts`).
20. Core mounts `/v1/sales` behind authentication, the module guard and idempotency (the `"/v1/"+id` route in
    `platform/httpx/router.go`), and `modules/sales/http.go` serves `GET /orders` (`listOrders`) under the
    `sales.read` permission, reading in one RLS-scoped transaction (`InTenantReadTx` in `list`,
    `modules/sales/service.go`).

**Watch it happen** (all read-only; `make psql` connects as `owletly`, the compose superuser, which bypasses RLS:
fine in development only):

```bash
cd services/core
go run ./cmd/owletly outbox status                 # lag, failures, consumers
go run ./cmd/owletly jobs list --limit=10          # the jobs the order enqueued
cd ../.. && make psql                              # then, inside psql:
#   SELECT type, occurred_at, published_at FROM platform.outbox ORDER BY occurred_at DESC LIMIT 8;
#   SELECT consumer, event_type, status FROM platform.inbox ORDER BY processed_at DESC LIMIT 8;
```

In Owletly ops (`http://localhost:5174`, `ops@owletly.local`, development only) open **Events & Outbox**; with NATS
running, JetStream's own view is `http://localhost:58222/jsz?streams=true`.

**Tests that pin this path:** `TestSubmitCreatesOrderAndIsIdempotent` and `TestSubmitConcurrentlyCreatesOneOrder`
(`modules/checkout/checkout_integration_test.go`), `TestAutoApproveWithoutShieldAndSubmit`
(`modules/sales/sales_integration_test.go`), and the black-box `TestQuoteToCash` and `TestInventoryConcurrency`
(`services/core/e2e/quote_to_cash_test.go`, `concurrency_test.go`).

## 6. The web side

All web code is one npm workspace tree (root `package.json`): React 19, Vite, strict TypeScript, Tailwind CSS v4,
TanStack Query and React Router ([ADR-0016](../adr/0016-frontend-react-vite-three-apps.md)). In development each Vite
server proxies the API paths (`/v1`, `/public`, `/hooks` and, where the app needs them, `/ops` and `/mcp`) to :8080,
so the apps call core on their own origin (`apps/<app>/vite.config.ts`).

```bash
npm ci                         # once, at the repository root (large: not next to a Go build)
npm run dev:console            # :5173 (dev:ops :5174, dev:checkout :5175, dev:site :5176)
npm run typecheck && npm test && npm run lint
```

### 6.1 `packages/sdk`

`createClient` (`src/client.ts`) handles the base URL, the bearer token, an `Idempotency-Key` when a call asks for one
(`idempotencyKey: true` or a key of its own) and cursor pages; errors arrive as `ProblemError` with the server's
`code` (`src/problem.ts`). Each module has one file, `src/modules/<id>.ts`, with its calls (for example
`sales.listOrders`), query keys and helpers; the request and response types it re-exports are generated from the Go
types into `src/generated/<id>.generated.ts` (`cd services/core && go run ./cmd/gen-sdk`; never edited by hand,
[compaction §9](../architecture/compaction.md)), and only what Go cannot say (query parameters, template literals, a
deliberately looser view) is written in the module. React hooks wrap the calls: `useOwletlyQuery` and
`useOwletlyMutation` (`src/react.tsx`). The apps call core through these files.

### 6.2 `packages/ui`

The design system on the brand tokens: `src/components/` (`AppShell`, `DataTable`, `Money`, `Dialog`, `Tabs`, …),
`src/schema-form/` (the generic `SchemaForm` that renders a module's settings schema in ops), `src/markdown/` (the KB
renderer, with Mermaid), `src/styles/tokens.css`. Brand rules: [brand guidelines](../brand/brand-guidelines.md).

### 6.3 `apps/console`

| Path | What it holds |
|---|---|
| `src/app/` | The API client and auth store (`owletly.ts`), the router (`router.tsx`), sign-in guard |
| `src/shell/` | Layout, sidebar (`nav.ts` groups the entries by product; the Owletly items sit at the foot), command palette, locked-module and suspended-workspace screens |
| `src/modules/index.ts` | The registry: one import per module; the shell builds the router, sidebar and palette from it |
| `src/modules/<id>/` | One folder per module, owned by its team: `routes.tsx` (nav entries and lazy routes, via `defineModule`; entries marked `paletteOnly` appear in the command palette, not the sidebar), `pages/`, `components/`, `lib/` (queries, labels) |
| `src/pages/` | Pages outside the modules: home, login, settings, OAuth consent |

Adding a page to a module never needs a shell change: add a route to that module's `routes.tsx`.

### 6.4 `apps/ops`

`src/app/router.tsx` lists the pages: modules, tenants, jobs, events, audit, incidents, the KB, billing, revenue,
tax, the academy, connect and the alpha, among others. `src/panels/` holds the generic panels (`SettingsPanel`,
`FlagsPanel`, `ActionsPanel`, `KillSwitchPanel`, `HealthPanel`) that work for any module from its manifest. The
**Knowledge Base** page reads this folder through `GET /ops/v1/kb`. Hardening: [security](../architecture/security.md)
§3.5.

### 6.5 `apps/checkout`

The public shopper pages (`src/lib/route.ts`): checkout and order status (`/o/`), try-on (`/try/`), play (`/play/`)
and the payment simulator's TEST page (`/pay/sim/`, simulator mode only). Copy is Bangla and English
(`src/checkout/copy.bn.ts`, `copy.en.ts`). The shop is the seller on every screen; Owletly appears at most as the
"Powered by" footer (D-587, [contract](../architecture/00-architecture-contract.md) §1). Module behaviour:
[`modules/checkout.md`](../architecture/modules/checkout.md).

## 7. Where the tests are

| Layer | Where | Run | Notes |
|---|---|---|---|
| Go unit | `*_test.go` beside the code (`crm/domain_test.go`, `sales/pricing_test.go`) | `make test-unit` | No database; integration tests skip themselves |
| Go integration | `*_integration_test.go`, built on `testkit` (`internal/platform/testkit`) | `make test` (needs `make up`), or one package as in §3 | A throw-away database per test package; ports you do not register are faked with `ports.Replace`; an error a test does not expect ends it in one line, `must.NoErr(t, err)` (`testkit/must`, which any package's tests can import) |
| Platform reference | `internal/platform/testkit/testmod` and the tests in `internal/platform/db`, `events`, `jobs`, `httpx` | with the Go tests | A complete minimal module to copy from |
| Repository guards | `internal/modules/all/*_test.go` | with the Go tests | KB tables render on GitHub, module docs quote their manifests, README and overview count the registered modules, brand colours, reserved domains |
| CLI | `cmd/owletly/*_integration_test.go` | with the Go tests | |
| End to end | `services/core/e2e/` | `make e2e`, one scenario with `make e2e E2E_RUN=TestQuoteToCash` | Against a **running** stack; creates data; local hosts only ([e2e runbook](../runbooks/e2e.md)) |
| Brain | `services/brain/tests/` | `make brain-test` | ruff, then pytest |
| Web | `*.test.ts` and `*.test.tsx` beside the code in `apps/*` and `packages/*`; `deploy/web/*.test.ts` run with the ops workspace | `make web-test`, `make web-typecheck`, `make web-lint` | vitest with Testing Library; the console's pages render on a fake core with `apps/console/src/test/harness.tsx` (`fakeApi`, `me`, `renderAt`, `OWNER`) |
| Zapier, Make, n8n | `integrations/apps/*/test/` | `node --test 'integrations/apps/*/test/*.test.*'` | |
| Deploy | `deploy/prod/tests/`, `deploy/web/validate.sh` | `make prod-test`, `make prod-validate-web` | Need Docker |

CI (`.github/workflows/ci.yml`) runs everything above except the end-to-end suite; what each job runs, and the
narrower day-one gate for your machine, are in [how we work](how-we-work.md) §4. A bug you fix gets a regression
test and a [bug log](../logbook/bugs.md) entry ([KB index](../README.md) §4.3).

## 8. The rules, in the code

The rules and their reasons are in [start here](README.md) §5. This is where you will meet each one while reading.

| Rule | Where it shows in the code |
|---|---|
| Tenancy is row-level security | `platform.enable_tenant_rls` (`platform/migrations/0001_platform.sql`, line 29) in every module migration; `InTenantTx` (`platform/db/db.go`) in every service write; `SET ROLE owletly_app` in `db.Open` |
| No cross-module imports | Port files in `internal/contracts/` with their owner on line 1; `ports.Get` at call time; the grep in §4.2 |
| Events through the outbox | `Bus.PublishTx` inside `InTenantTx` (crm `publish` in `service.go`, sales `publishOrderEvent` in `events.go`); idempotent handlers (the comment above crm's `subscriptions` in `events.go` explains how) |
| Migrations are forward-only | `migrations/NNNN_description.sql` per module (crm `0003_order_refunds.sql` is a later change, not an edit); `make migrate-verify` |
| Money in minor units with a currency | `bigint …_minor` plus `currency char(3)` in every money column; `money.Amount` |
| No secrets in the repository | `.env.example` holds only fake development values; third-party secrets go through the vault (§4.7) |
| A new dependency needs an ADR | The direct `require` block of `services/core/go.mod`: a new line there needs an ADR (contract §3); the root `package-lock.json` is committed and installed with `npm ci` |
| Owletly never holds buyer money (D-587) | `integrations/payment/stripe_d587_test.go`; payments go to the merchant's own provider account ([ADR-0021](../adr/0021-payment-providers.md)) |
| No platform-sourced data for AI training (D-746) | `integrations/brain/data_policy_test.go`: live data is marked so the brain never sends it to a backend that may train on it |
| Nagad only for Owletly's own subscriptions (D-1120) | `modules/checkout/migrations/0005_nagad_subscriptions_only.sql` removed Nagad from checkout |
| How the name is written (D-1081) | Prose says Owletly; identifiers (`owletly-core`, `OWLETLY_*`, `@owletly/*`, module ids) never change ([name-casing inventory](../product/name-casing-inventory.md)) |
| The KB changes with the code | Each module documents itself in `kb/architecture/modules/<id>.md`; the guards in `internal/modules/all` fail when the KB and the manifests disagree |

The decisions are rows in the [decision log](../decisions/decision-log.md); search it for the D-number.

## 9. Next

1. Read your module's document in [`architecture/modules/`](../architecture/modules/README.md), then its
   `module.go` and `events.go` side by side.
2. Read [overview](../architecture/overview.md) §6 for the other runtime flows (live selling, the ledger postings, a
   kill switch, online payments, subscriptions) and find each arrow in the code the way §5 did.
3. Before your first migration or event: [data model](../architecture/data-model.md) §3 and
   [event catalog](../architecture/event-catalog.md) §7.
4. When this page sent you to a symbol that has moved or been renamed, fix the pointer: that is a good first change.
   This script, from the repository root, prints every pointer of §5 that no longer matches its file (it prints
   nothing when all are found):

```bash
c=services/core/internal
check() { grep -qF -- "$2" "$1" 2>/dev/null || echo "moved or renamed: $1: $2"; }
check apps/checkout/src/lib/route.ts "'order']"
check apps/checkout/src/checkout/CheckoutForm.tsx 'const onSubmit'
check apps/checkout/src/checkout/CheckoutForm.tsx 'One key per intent'
check packages/sdk/src/modules/checkout.ts '  submit: ('
check $c/platform/httpx/router.go 'r.Route("/public/v1/"+id'
check $c/platform/httpx/idempotency.go 'func Idempotency('
check $c/modules/checkout/http.go 'r.Post("/links/{token}/submit", httpx.H(m.publicSubmit))'
check $c/modules/checkout/public_submit.go 'func (s *service) Submit('
check $c/modules/checkout/public.go 'func (s *service) resolve('
check $c/modules/checkout/public.go 'httpx.CheckModuleFor('
check $c/modules/checkout/public_submit.go 'func (s *service) resolveContact('
check $c/modules/checkout/public_submit.go 'sales joins this transaction'
check $c/modules/checkout/public_submit.go 'func (s *service) place('
check $c/modules/checkout/public_submit.go 'EventSubmissionReceived'
check $c/modules/checkout/online.go 'func (s *service) placeOnline('
check $c/modules/checkout/service.go 'func (s *service) issueTx('
check $c/modules/sales/port.go 'func (p ordersPort) CreateOrderWith('
check $c/modules/sales/service.go 'func (s *service) create('
check $c/modules/sales/confirm.go 'func (s *service) confirmTx('
check $c/modules/sales/confirm.go 'func (s *service) reserve('
check $c/modules/sales/confirm.go 'func (s *service) autoApprove('
check $c/modules/sales/service.go 'func (s *service) list('
check $c/modules/sales/transitions.go 'func (s *service) applyTransition('
check $c/modules/sales/events.go 'func (s *service) publishOrderEvent('
check $c/modules/sales/http.go 'Get("/orders", httpx.H(m.listOrders))'
check $c/modules/shield/module.go '{Name: "assess_order"'
check $c/modules/shield/events.go 'func (s *service) onPendingVerification('
check $c/modules/crm/events.go '{Name: "order_stats"'
check $c/modules/crm/events.go 'func (s *service) onOrderEvent('
check apps/console/src/modules/sales/pages/Orders.tsx 'sales.listOrders('
check packages/sdk/src/modules/sales.ts '  listOrders: ('
```
