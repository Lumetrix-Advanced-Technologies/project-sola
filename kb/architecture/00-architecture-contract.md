# Owletly — Architecture Contract (binding)

> Status: **Accepted** · Owner: Platform · Created 2026-11-17 · Last amended 2026-12-25 ([ADR-0029](../adr/0029-branches-branch-scoped-roles-and-pos.md): `pos` in the §1 product map and the §4 tier table, the port it provides); 2026-12-19 ([ADR-0026](../adr/0026-alpha-on-production-and-sovereign-stack.md): the `notify` module in the §1 product map and the §4 tier table, its three ports in §7; the manifest names quoted in §1 as the manifests write them since D-1081; BUG-1057, BUG-1060) · before that 2026-12-05 (ADR-0025 Owletly connect: product map, tiers, the connect ports of §7, the `commerce` kind, official APIs only and the vault in §8, secrets never replayed by `Idempotency-Key` in §10, channel-fulfilled marketplace orders)
> This document is the single source of truth every engineer (human or agent) builds against.
> Changing anything here requires a new ADR in `kb/adr/` and an entry in `kb/decisions/decision-log.md`.

Owletly is an **AI-native business operating system**: an ERP + CRM hybrid built for conversation-driven,
cash-on-delivery-heavy commerce (Bangladesh first, emerging markets next). It competes with Odoo on
breadth (finance, inventory, sales, CRM) and beats it on AI, social commerce, risk and operations.

---

## 1. Product family → technical modules

The product is **Owletly** ([owletly.com](https://owletly.com); formerly code-named Sola). Brand and product map:
D-661, D-662 (founders, 2026-12-03); [ADR-0023](../adr/0023-rebrand-to-owletly.md) records the rebrand and supersedes ADR-0017's family.

| Brand product | Colour | Technical module id(s) | Manifest `Product` | Scope |
|---|---|---|---|---|
| **Owletly** (parent / platform) | ink `#0E2E32`, owl teal `#239588` | `identity`, `ops` ("Owletly ops"), `payments`, `billing`, `connect` ("Owletly connect" → *Apps & channels*), `notify` | `owletly` | tenants, companies, users, RBAC, API keys, control plane; shopper → merchant online payments (`payments`, Flow B) and merchant → Owletly subscriptions (`billing`, Flow A), [ADR-0021](../adr/0021-payment-providers.md); every store, marketplace and catalog the business sells on (Shopify, WooCommerce, Daraz, Amazon, Whop, Meta catalog, Google Merchant Center, AliExpress sourcing), one stock pool, channel orders and money into sales and books (`connect`, [ADR-0025](../adr/0025-owletly-connect-commerce-platforms.md)); Owletly's own email and SMS to the people of a workspace (invitations, the owners' alerts and billing notices) and the in-app feedback with its triage (`notify`, [ADR-0026](../adr/0026-alpha-on-production-and-sovereign-stack.md)), never a shop's messages to its customers (closer) |
| **owlERP** · business, stock and accounts | green `#228041` | `books`, `stock`, `shield`, `pulse`, `pos` | `erp` | double-entry ledger, chart of accounts, journals, taxes/VAT, invoices, credit notes, payments, FX, reports (`books`); catalog (incl. seasonal/event pricing), branches, warehouses, locations, stock moves, reservations, lots/serials, reorder rules, purchase orders (`stock`); delivery and COD safety: COD fraud scoring, courier telemetry, Bengali voice confirmation, advance-fee gateway, courier booking/dispatch (`shield`); ad attribution (Meta), net realized profit, KPIs (`pulse`); the counter: registers per branch, cash sessions, counter sales as sales orders with record-only counter payments, returns (`pos`, [ADR-0029](../adr/0029-branches-branch-scoped-roles-and-pos.md)) |
| **owlKEEPER** · AI sales agent ("Your AI shopkeeper that never sleeps.") | owl teal `#239588` | `crm`, `sales`, `closer`, `checkout`, `play`, `pilot` | `keeper` | contacts/pipeline (CRM), quote→order→invoice (sales), AI sales agent + omnichannel inbox (closer), mobile checkout pages (checkout), in-chat games and vouchers (play), the owner-controlled autopilot: a closed action catalogue run as the workspace's agent principal within the owner's policies (`pilot`, [ADR-0030](../adr/0030-agent-runtime-and-owner-policies.md)) |
| **owlLIVE** · live selling | blue `#2450D3` | `live` | `live` | live-stream sessions, comment code parser, timed stock locks, private checkout links |
| **owlEDU** · learning | sky `#1D85C4` | `edu` | `edu` | the merchant academy: global bilingual (bn/en) courses and lessons authored by the Owletly team in ops, contextual tips, server-graded quizzes, per-user progress and streaks ([modules/edu.md](modules/edu.md), D-663) |
| **owlXR** · AR try-on and 3D | indigo `#5048E0` | `try` | `xr` | WebAR try-on assets, 3D/360 viewers |

Manifest `Name`s read "<product> · <module>", e.g. `owlERP · Books`, `owlKEEPER · Inbox & AI agent`,
`owlEDU · Academy`, `Owletly ops`; every module of a product carries the product's colour. Module ids never change
with the brand.

**Rename depth (D-664, D-738).** Everything people see says Owletly, and since 2026-12-04 so does everything engineers
see ([ADR-0024](../adr/0024-full-rename-to-owletly.md)): the Go module path `github.com/patihash/owletly/core`, the
`OWLETLY_` settings prefix, `owletly-core` / `owletly-brain` service and binary names and the `owletly` CLI, npm packages
(`@owletly/ui`, `@owletly/sdk`, …), the Docker Compose project, the `owletly` database with roles `owletly` / `owletly_app`
and test databases `owletly_t_*`, event subjects (`owletly.<type>`, stream `OWLETLY`), the JWT issuer `owletly`, the
`owletly_sk_` API key prefix, webhook headers (`X-Owletly-*`), provider metadata keys (`owletly_*`), idempotency keys
(`owletly:<tenant>:…`), metric names (`owletly_*`), browser-storage keys (`owletly.*`), CSS motion classes and stored enum
values such as `owletly_managed`. Module ids and schemas are named by module, never by product. Problem types are
`urn:owletly:problem:<code>`, the demo platform admin is `ops@owletly.local`, platform invoices are numbered `OWL-BD-…` /
`OWL-INT-…` (D-736). Provider-side identifiers with length limits use `OWL` (Nagad order ids). Append-only records keep
the old name as written (KB README).

**Owletly's role (D-587).** Owletly is the business owner's dashboard and never takes buyer payments. Shopper-facing
pages present the merchant as the seller; Owletly appears to shoppers at most as a small "Powered by Owletly" footer
(checkout setting `show_powered_by`, default on). The AI agent and the voice-confirmation calls speak as the shop's
assistant, never as Owletly (closer `persona_name` empty = "<shop name> assistant"; owletly-brain rejects replies naming
the vendor).

Payment features are named by function inside the parent family, never as a product (no "owlPAY" or other
payments-led naming, `kb/brand/brand-guidelines.md` §3.1): `payments` and `billing` carry `Product: "owletly"`
(ADR-0021). Payment rails follow the tenant's **country pack** (`internal/platform/countrypack`, ADR-0019):
Bangladesh = bKash and Nagad, both first-class (cash on delivery stays the checkout default; no cards for Bangladeshi shoppers at launch),
every other country = international processors, Stripe first (Stripe-hosted Checkout only, SAQ A). **Tax follows the workspace's country, locked**
(`internal/platform/taxpack`, [ADR-0022](../adr/0022-tax-per-market-country-locked.md)): Bangladesh VAT, Australian GST, and an explicit `UNCONFIGURED` regime (no tax computed) everywhere else; a workspace can never use another country's tax codes.

Brand base tokens: background `#F3F8F7`, ink `#0E2E32`, secondary text `#26474B`, muted text `#415F62`, owl teal
`#239588`, beak `#FCBF5A`. Wordmark: lowercase **owletly** in a heavy geometric sans, ink, where the `o` is an **owl
face** (teal disc, two white eyes with ink pupils and small up-right glints, a small `#FCBF5A` beak; the pupils sit slightly toward the beak and down as measured on the founders' samples, D-681); the parent
mark adds two pointed ear tufts. Product wordmarks are "owl" in ink + the SUFFIX in the product colour, uppercase,
with the owl-face `o` filled in the product colour. App icon: rounded square in ink with the teal owl. Source art:
`brand/source/owletly-wordmark.png`, `owletly-owlkeeper-appicon.png`, `owletly-family.png`; tokens and guidelines:
`kb/brand/brand-guidelines.md`.

## 2. Repository layout

```
/                         monorepo root (git)
├─ kb/                    knowledge base (ADRs, architecture, product, logbook, runbooks) — see §12
├─ brand/                 source art + generated SVG logos + tokens.json
├─ services/core/         Go modular monolith "owletly-core"   (go module: github.com/patihash/owletly/core)
│  ├─ cmd/owletly-core/      HTTP API + workers (single binary, role via flags)
│  ├─ cmd/owletly/           CLI: migrate | seed | modules | outbox | jobs
│  ├─ internal/platform/  config, db, httpx, auth, tenancy, events, outbox, jobs, settings, flags,
│  │                      audit, money, ids, clock, telemetry, module (registry), countrypack, taxpack, addressform,
│  │                      linktoken (public link tokens), testkit
│  ├─ internal/contracts/ cross-module port interfaces + shared DTOs (§7)
│  ├─ internal/integrations/<kind>/  provider interfaces + adapters + simulators (§8)
│  └─ internal/modules/<id>/          one directory per module (§4)
├─ services/brain/        Python FastAPI "owletly-brain" (NLP, RAG embeddings, LLM, voice) (§9)
├─ apps/console/          merchant workspace SPA (every owletly product)
├─ apps/ops/              operations control plane SPA (module-by-module control)
├─ apps/checkout/         mobile order/checkout landing page (public)
├─ packages/ui/           React design system built on brand tokens
├─ packages/sdk/          typed TS client for owletly-core
├─ docker-compose.yml     postgres(pgvector) + redis + nats (+ optional app containers)
└─ Makefile               dev, test, lint, migrate, seed, up, down
```

## 3. Stack & local ports

| Concern | Choice |
|---|---|
| Core language | Go 1.27 (module `github.com/patihash/owletly/core`) |
| HTTP | `github.com/go-chi/chi/v5` |
| DB | PostgreSQL 17 + pgvector (`pgvector/pgvector:pg17`), driver `github.com/jackc/pgx/v5` (pgxpool) |
| Events | NATS JetStream (`github.com/nats-io/nats.go`) + transactional outbox; in-process bus when `OWLETLY_NATS_URL` empty |
| Cache / rate-limit | Redis (`github.com/redis/go-redis/v9`); in-memory fallback when `OWLETLY_REDIS_URL` empty |
| Jobs | Postgres `SKIP LOCKED` queue (`platform.jobs`) — no Asynq (see ADR) |
| Auth | JWT HS256 (`github.com/golang-jwt/jwt/v5`), passwords argon2id (`golang.org/x/crypto`), API keys |
| JSON Schema | `github.com/santhosh-tekuri/jsonschema/v6` |
| IDs | UUIDv7 (`github.com/google/uuid`, `uuid.NewV7`) |
| Metrics | Prometheus (`github.com/prometheus/client_golang`) at `/metrics` |
| Logs | `log/slog` JSON |
| AI service | Python 3.12+ FastAPI + uvicorn + pydantic v2; Anthropic Claude (optional, via `ANTHROPIC_API_KEY`) |
| Frontend | React 19 + Vite + TypeScript (strict) + Tailwind CSS v4 + TanStack Query v5 + React Router v7 + lucide-react; npm workspaces (recharts, never used, was dropped in compaction K1) |

Only the Go deps above (plus `github.com/pgvector/pgvector-go`, `github.com/stretchr/testify`) are pre-approved.
Prefer stdlib. Do not add others without an ADR.

| Port | Service |
|---|---|
| 8080 | owletly-core API |
| 8090 | owletly-brain |
| 5173 / 5174 / 5175 | console / ops / checkout (Vite dev) |
| 55432 | Postgres (user `owletly`, pass `owletly`, db `owletly`) |
| 56379 | Redis |
| 54222 / 58222 | NATS client / monitoring |

Environment variables (all prefixed `OWLETLY_`, documented in `.env.example`): `OWLETLY_ENV` (dev|test|prod),
`OWLETLY_HTTP_ADDR`, `OWLETLY_ADMIN_ADDR` (optional second listener for `/healthz`, `/readyz` and `/metrics`),
`OWLETLY_TRUSTED_PROXIES` and `OWLETLY_CLIENT_IP_HEADER` (whose forwarding header names the client), `OWLETLY_DRAIN_DELAY`
(the draining `/readyz` before a shutdown), `OWLETLY_DATABASE_URL`, `OWLETLY_TEST_DATABASE_URL`, `OWLETLY_NATS_URL`, `OWLETLY_REDIS_URL`,
`OWLETLY_JWT_SECRET`, `OWLETLY_PII_PEPPER` (HMAC key for phone hashing), `OWLETLY_LINK_SECRET` (signed public links),
`OWLETLY_BRAIN_URL`, `OWLETLY_KB_DIR` (path to `kb/`, served read-only to ops), `OWLETLY_PUBLIC_BASE_URL` (the
checkout), `OWLETLY_PUBLIC_API_URL` (the API's own origin, no path; required in prod), `OWLETLY_CONSOLE_URL` and
`OWLETLY_OPS_URL` (the consoles' origins; guessed when unset: in prod the console from the first credential CORS
origin, else from the checkout's host), `OWLETLY_INTEGRATIONS_MODE`
(`simulator` | `live`, default `simulator`), `OWLETLY_CORS_ORIGINS`, `OWLETLY_CORS_CREDENTIAL_ORIGINS`
([deploy §1.7](../runbooks/deploy.md#17-public-origins-the-api-the-web-apps-and-cors)).

## 4. Module system (the heart of the contract)

Every module lives in `internal/modules/<id>/` and exposes `func New() module.Module`.
All modules are listed once in `internal/modules/all/all.go` (the only shared registration file).

```go
package module // internal/platform/module

type Manifest struct {
    ID           string            // "books" — lowercase, stable, used in URLs/tables/events
    Product      string            // brand product: "owletly" | "erp" | "keeper" | "live" | "edu" | "xr"
    Name         string            // display: "owlERP · Books" (<product> · <module>, §1)
    Tagline      string
    Color        string            // brand hex
    Version      string            // semver of the module
    Tier         string            // "platform" | "core" | "suite" | "extension"
    DependsOn    []string          // module ids that must init first
    Permissions  []Permission      // {Key: "books.journal.post", Description}
    Settings     SettingsSpec      // {Schema: JSON Schema (map[string]any), Defaults: map[string]any}
    Flags        []FlagSpec        // {Key: "books.multi_currency", Description, Default}
    Actions      []ActionSpec      // ops-invokable: {Key, Title, Description, InputSchema, Dangerous, Scope:"tenant"|"global"}
    Publishes    []string          // event types this module emits
    Consumes     []string          // event types it subscribes to
    Integrations []string          // e.g. "courier.steadfast", "wallet.bkash"
    Metrics      []string          // metric names it exports (for ops display)
}

type Module interface {
    Manifest() Manifest
    Migrations() fs.FS                    // embed.FS rooted at the migrations dir, or nil
    Init(ctx context.Context, d *Deps) error
}

// Optional capabilities, discovered by type assertion:
type Router       interface { Routes(r chi.Router) }        // mounted at /v1/{id}      (auth + tenant + module-enabled guard)
type PublicRouter interface { PublicRoutes(r chi.Router) }  // mounted at /public/v1/{id} (no auth; rate-limited)
type HookRouter   interface { Hooks(r chi.Router) }         // mounted at /hooks/{id}    (provider webhooks; signature-verified by module)
type Subscriber   interface { Subscriptions() []events.Subscription }
type ActionRunner interface { RunAction(ctx context.Context, call ActionCall) (any, error) }
type HealthChecker interface { Health(ctx context.Context) Health }   // {Status: "ok"|"degraded"|"down", Details map[string]any}
type Starter      interface { Start(ctx context.Context) error }      // background loops (stop on ctx cancel)
```

`Deps` (constructed by the platform, passed to `Init`):

```go
type Deps struct {
    DB       *db.DB            // pgxpool wrapper (see §5)
    Bus      events.Bus        // PublishTx(ctx, tx, evt) writes to outbox inside caller's tx
    Jobs     *jobs.Queue       // EnqueueTx(ctx, tx, jobs.Job{...}); Register(kind, handler); Every(kind, interval)
    Settings *settings.Store   // Effective(ctx, tenantID, moduleID) (map), Decode(ctx, tenantID, moduleID, &dst)
    Flags    *flags.Store      // Enabled(ctx, tenantID, key) bool
    Audit    *audit.Logger     // Record(ctx, tx, audit.Entry{...})
    Ports    *ports.Registry   // ports.Provide[T](reg, impl) / ports.Get[T](reg) — §7
    Integr   *integrations.Hub // typed provider access — §8
    Cache    cache.Cache       // Redis or memory
    Log      *slog.Logger
    Clock    clock.Clock       // Now() — injectable for tests (Asia/Dhaka helpers in clock)
    Config   config.Config
    Metrics  *telemetry.Metrics
}
```

Registered modules by tier (`internal/modules/all/all.go`; 15 since ADR-0021, 16 since ADR-0023, 17 since ADR-0025, 18 since ADR-0026, 19 since ADR-0029, 20 since ADR-0030; `kb_contract_test.go` checks this table and the §1 map against the manifests):

| Tier | Modules |
|---|---|
| `platform` (always on, exempt from tenant enablement) | `identity`, `ops`, `billing`, `notify` |
| `core` | `books`, `stock`, `crm`, `sales`, `payments` |
| `suite` | `closer`, `checkout`, `shield`, `live`, `pulse`, `edu`, `connect`, `pos`, `pilot` |
| `extension` | `try`, `play` |

`payments` (core, Flow B: attempts, refunds, settlements, disputes, `/hooks/payments/{provider}`) and `billing`
(platform, Flow A: plans, subscriptions, platform invoices, dunning, entitlements, `/hooks/billing/{provider}`) were
added by [ADR-0021](../adr/0021-payment-providers.md); both depend on `identity` and reach tenant data only through
`contracts.Workspace`. `edu` (owlEDU, suite) was added by [ADR-0023](../adr/0023-rebrand-to-owletly.md); it depends on `identity`, holds global
course content next to per-tenant progress ([`modules/edu.md`](modules/edu.md) §4) and is authored from ops through `contracts.Academy`.
`connect` (Owletly connect, suite, [ADR-0025](../adr/0025-owletly-connect-commerce-platforms.md)) depends on `identity`, `stock`, `sales` and
`books` (seed order only; every port is resolved lazily) and reaches them, `crm` and `checkout` only through `contracts`
([`modules/connect.md`](modules/connect.md)). `notify` (Owletly · Notifications, platform, [ADR-0026](../adr/0026-alpha-on-production-and-sovereign-stack.md),
registered 2026-12-07) depends on `identity` and provides `contracts.Notifier`, `contracts.Invitations` and
`contracts.FeedbackDesk` (§7); it is the one module that sends email or SMS for Owletly, through its own mail server and
licensed SMS aggregators, with a simulator for every transport ([`modules/notify.md`](modules/notify.md)). `pos`
(owlERP · POS, suite, [ADR-0029](../adr/0029-branches-branch-scoped-roles-and-pos.md), registered 2026-12-25) depends on
`identity`, `stock`, `sales`, `books` and `crm` and provides `contracts.POSDays` (the POS day for ops; billing counts POS
outlets through its `UsageCounter` extension): a counter sale is a sales order rung up through
`contracts.Orders` (channel `pos`, `source.pos_sale_id`), returns go through `contracts.OrderReturns`, and counter
payments are recorded through books' `Invoicing` and `PaymentRefunds`, never initiated (D-587, D-1679;
[`modules/pos.md`](modules/pos.md)).

Rules:
1. A module **never imports another module's package**. Cross-module calls go through `internal/contracts`
   interfaces resolved from `Deps.Ports`, or through events. Modules provide their ports in `Init`.
   Modules are initialised in topological `DependsOn` order; resolve ports lazily (at call time) when the
   provider is not a declared dependency.
2. Each module owns a Postgres **schema** named after its id (`books.accounts`, `stock.products`, …).
   No module reads or writes another module's schema.
3. Module directory layout: `module.go` (New, Manifest, Init, capabilities), `domain.go` (types, invariants),
   `store.go` (SQL), `service.go` (use-cases), `http.go` (handlers), `events.go`, `migrations/0001_init.sql`…,
   `*_test.go`. Larger modules may add sub-files.
4. Settings, flags and actions declared in the manifest are **automatically controllable from the ops console**.
   Anything an operator may need to tune at runtime must be a setting/flag/action — never a hard-coded constant.

## 5. Data & persistence conventions

- Migrations: per-module, embedded, files `NNNN_description.sql` (4-digit, start 0001). Applied in module
  dependency order; tracked in `platform.schema_migrations(module text, version int, applied_at)`.
  Forward-only. Each file runs in one transaction.
- Every tenant-owned table has `tenant_id uuid not null` as the first column after `id`, and is enrolled with
  `SELECT platform.enable_tenant_rls('<schema>.<table>');` which enables + **forces** RLS with policy
  `tenant_id = current_setting('app.tenant_id', true)::uuid OR current_setting('app.bypass_rls', true) = 'on'`.
- Access: `db.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error)` sets `app.tenant_id` (tx-local) — the only way
  modules touch tenant data. `db.InPlatformTx(ctx, fn)` sets `app.bypass_rls=on` — **ops/platform code only**.
  Read-write transactions run at READ COMMITTED; the read-only variants (`InTenantReadTx`, `InPlatformReadTx`) run
  READ ONLY at **REPEATABLE READ**, so every statement of one read sees the same snapshot (a view composed of several
  queries never shows half of a concurrent commit; 2026-12-04, `platform/db` `TestReadTxIsOneSnapshot`).
- Primary keys `id uuid` (UUIDv7 generated in Go). Timestamps `timestamptz` (`created_at`, `updated_at`).
  Soft delete only where business needs it (`archived_at`). Optimistic locking via `version int` where edits race.
- **Money**: `bigint` minor units (paisa) + `currency char(3)` (ISO 4217, default `BDT`). Go type
  `money.Amount{Minor int64, Currency string}`. API fields are `<name>_minor` + `currency`. Never floats.
  FX rates `numeric(18,8)`. Quantities `numeric(18,4)` in DB, `string` decimal in API where fractional.
- PII: raw phone numbers only inside tenant-scoped tables. Cross-tenant/network data keys on
  `phone_hmac = HMAC-SHA256(OWLETLY_PII_PEPPER, E.164 phone)` — never plain SHA-256 (BD phone space is brute-forceable).
  Phones normalised to E.164 (`+8801XXXXXXXXX`) by `contracts.NormalizePhone`.
- Platform schema `platform.*` (owned by platform): `tenants`, `schema_migrations`, `outbox`, `inbox`, `jobs`,
  `module_settings`, `feature_flags`, `tenant_modules`, `kill_switches`, `audit_log`, `incidents`, `idempotency_keys`.

## 6. Events

Envelope (`internal/platform/events`):
```go
type Event struct {
    ID uuid.UUID; Type string; TenantID uuid.UUID; Source string; Subject string
    OccurredAt time.Time; Version int; CorrelationID string; CausationID string
    Data json.RawMessage
}
```
- Type naming: `<module>.<entity>.<past_tense_verb>` — e.g. `sales.order.confirmed`, `shield.assessment.completed`.
  NATS subject: `owletly.<type>`; JetStream stream `OWLETLY` (subjects `owletly.>`), durable consumer per subscription
  named `<module>__<handler>`.
- Publish **only** via `Bus.PublishTx` inside the business transaction (outbox). The relay ships rows to NATS
  (or dispatches in-process) and marks `published_at`. Consumers are idempotent via `platform.inbox(consumer, event_id)`.
- Every event type is listed in the emitting module's `Manifest.Publishes` and documented in
  `kb/architecture/event-catalog.md` with its payload.

## 7. Cross-module ports (`internal/contracts`)

Interfaces + DTOs (names are binding; methods may be extended, not renamed):

| Port | Provider | Key methods |
|---|---|---|
| `contracts.Catalog` | stock | `GetProduct`, `GetProductBySKU`, `SearchProducts(q, limit)`, `QuotePrice(productID, at time.Time) (Quote, error)` — seasonal/event/off-season logic, returns `Quote{Price money.Amount, Rule string, Available bool, PreOrder bool}` |
| `contracts.Inventory` | stock | `Reserve(ReserveRequest{Ref, Lines, TTL}) (Reservation, error)`, `Release(ref)`, `Commit(ref)` (reservation → outgoing stock move), `Available(productID, warehouseID)` |
| `contracts.Ledger` | books | `Post(JournalEntryInput) (JournalEntryID, error)` (must balance), `AccountByCode(code)` |
| `contracts.Invoicing` | books | `InvoiceFromOrder(OrderSnapshot) (InvoiceRef, error)`, `RecordPayment(PaymentInput)` |
| `contracts.PaymentRefunds` | books | `RefundRecordedPayment(RecordedRefundInput{Method, Reference, Amount, RefundReference, RefundedAt, Reason}) (PaymentRef, error)` — money a channel collected (a recorded payment) and paid back to the buyer itself: an outbound refund of it from the same money account, idempotent per refund reference (connect, 2026-12-04) |
| `contracts.OrderCredits` | books | `CreditOrder(OrderCreditInput{OrderID, Amount, Reference, Reason, CreditedAt}) (OrderCreditResult, error)` — a channel lowered an invoiced order (partial refund, items cancelled after dispatch): the order's invoice credited by the amount, idempotent per reference; 409 `order_not_invoiced` before the invoice (connect, 2026-12-05) |
| `contracts.Orders` | sales | `CreateOrder(CreateOrderInput)`, `GetOrder(id)`, `Transition(id, toStatus, reason)`, `AttachTracking(id, courier, trackingID)` |
| `contracts.Contacts` | crm | `UpsertByPhone`, `UpsertByChannelIdentity(channel, externalID, profile)`, `GetContact(id)` |
| `contracts.Risk` | shield | `Assess(AssessInput) (Assessment, error)` |
| `contracts.Links` | checkout | `IssueOrderLink(LinkInput) (url string, token string, err)` |
| `contracts.Messenger` | closer | `SendToContact(contactID, channel, Message)` (for other modules to message customers) |
| `contracts.Workspace` | identity | `Profile(tenantID) (WorkspaceProfile{TenantID, Name, Slug, Country, Currency, Timezone, Locale, Plan, Status, Pack countrypack.Pack}, error)`, `Owners(tenantID) ([]WorkspaceUser{ID, Name, Email}, error)` — tenant profile and its country pack, so modules never read `platform.tenants` (ADR-0019, ADR-0021) |
| `contracts.Payments` | payments | `ListProviders(tenantID) ([]PaymentProviderStatus{Name, Available, Enabled, Ready, Default, Mode, Methods, Reason}, error)`, `CreatePayment(tenantID, PaymentRequest{Purpose, RefType, RefID, Amount, Description, Customer, ReturnURL, CancelURL, Provider, IdempotencyKey}) (PaymentAttempt{ID, Status, Provider, NextAction, ExpiresAt, …}, error)`, `GetAttempt(tenantID, attemptID)`, `Refund(tenantID, attemptID, amount, reason) (PaymentRefund, error)`; typed errors `ErrProviderUnavailable`, `ErrProviderDisabled` (503), `ErrAmountMismatch`, … — Flow B (ADR-0021) |
| `contracts.Billing` | billing | `Subscription(tenantID) (SubscriptionSummary{Plan, Status, Rail, Collection, Currency, Amount, Interval, CurrentPeriodEnd, TrialEnd, PastDueSince, LegalIssuer, …}, error)`, `Entitlements(tenantID) (Entitlements{Plan, Status, Modules, Limits}, error)`; platform-wide, for ops only (callers must authorise; no `tenantID`): `Revenue(RevenueQuery) (RevenueReport, error)` and `TaxSummary(TaxSummaryQuery) (TaxSummary, error)` — Owletly's own revenue per settlement account and holder entity and the VAT / GST on its invoices (ADR-0022) — Flow A (ADR-0021) |
| `contracts.UsageCounter` | identity, sales, shield, closer (optional extension of `Workspace`, `Orders`, `Risk`, `Messenger`) | `CountUsage(tenantID, key, from, to) (n, ok, err)` — each module counts the billing limit it owns the data for (`seats`, `orders_per_month`, `shield_checks`, `ai_conversations`); billing compares with `Entitlements.Limits` and warns, never enforces yet (P2-14; [billing.md](modules/billing.md) §3.11.8, 2026-12-11) |
| `contracts.TaxRegimes` | books | `Workspace(tenantID) (WorkspaceTax{Country, Regime taxpack.Regime, Configured, RegistrationStatus, RegistrationID, ChargesTax, DefaultSalesCode, DefaultPurchaseCode, PricesInclusive, DocumentTitle, Warnings, …}, error)` — the tenant's country-locked tax regime (operator rate overrides applied) and the registration it declared; `Registry(tenantID or uuid.Nil) (*taxpack.Registry, error)` — the effective registry for platform callers such as billing, which taxes by the issuing entity's country. Callers without the port use `taxpack.Builtin()` (ADR-0022) |
| ~~`contracts.Connect`~~ | connect | **Removed 2026-12-05** (it had no cross-module caller): owlKEEPER's agent answers from Owletly's one stock pool and checkout, never "where else this is listed" (facts-only guardrail; [connect.md](modules/connect.md) §5 Ports). Where a product is listed stays inside connect (console, MCP tool `list_product_listings`). A future caller asks connect for a port shaped to its need (ADR-0025) |
| `contracts.Orders.ImportOrder` | sales | `ImportOrder(ImportOrderInput{Source MarketplaceRef, Customer, ShippingAddress, Lines []ImportLine, Currency, DeliveryFee, Discount, Payment, Tax, TaxInclusive}) (ImportOrderResult{Order, Created, Oversold}, error)` — idempotent per (connection, external order id), channel prices and the channel's tax kept as charged (ADR-0025) |
| `contracts.OrderRedaction` | sales | `RedactOrders(tenantID, orderIDs, reason) (erased, scheduled int, err)` — customer data of specific orders erased (finished at once, in-flight when they finish); separate port (connect privacy requests, 2026-12-04) |
| `contracts.MarketplaceOrderReducer` | sales | `ReduceImportedOrder(tenantID, orderID, ReduceImportInput{Lines, Total, Reason}) (OrderSnapshot, error)` — a channel lowered an imported order before dispatch: lines down to the channel's live quantities (stock released, reservation without expiry), total down to the channel's (rest as discount); separate port (connect, 2026-12-05) |
| `contracts.Shipping` | sales | `ShippingPolicy(tenantID) (ShippingPolicy{Model, Country, Currency, FlatRate, FreeOver, Pickup, PickupInstructions, ShipTo}, error)` — how the workspace charges delivery by its country pack's `DeliveryModel`: Bangladesh's inside / outside Dhaka zones, or outside Bangladesh the merchant's own shipping (flat rate per order, free-over threshold, pickup, countries shipped to); 503 `workspace_unavailable` while the workspace's model cannot be read. The charge itself always comes from `QuoteOrder`; separate port (checkout's international page, BUG-0490, 2026-12-18) |
| `contracts.ChannelContactErasure` | crm | `EraseChannelContacts(tenantID, EraseChannelContactsInput{OrderIDs, Reason}) (EraseChannelContactsResult{Erased, Kept}, error)` — erases the contacts that came only from those channel orders (crm data-subject erasure); separate port (connect disconnect / privacy, 2026-12-04) |
| `contracts.Ledger.EnsureAccount` | books | `EnsureAccount(tenantID, AccountSpec{Code, Name, Type, Subtype, ParentCode, Reconcilable}) (Account, error)` — per-connection clearing accounts `1158.<n>` (connect, 2026-12-04) |
| `contracts.ConnectOps` | connect | `OpsPlatforms`, `OpsAppCredentials` (hints only), `OpsConnections(tenantID, includeDisconnected)`, `OpsConnection`, `OpsSyncRuns`, `OpsWebhooks`, `OpsOrderLinks`, `OpsAllConnections(ConnectOpsQuery)`, `OpsPrivacyReviews(ref, limit)` — read-only views for ops, JSON passed through; never a token, a secret or buyer contact details; ops audits every per-workspace read (connect, 2026-12-05) |
| `contracts.MetaApp` | connect | `MetaAppConfig() (MetaAppConfig, ok, error)` — Owletly's one Meta app (from the `meta_catalog` app credentials) and the public origin, for closer (2026-12-04) |
| `contracts.MetaCatalogReview` | connect | `FlagMetaCatalogUser(userHash, ref) ([]ConnectionRef, error)` — flags the Meta catalog connections a Facebook user granted when Meta asks to delete that user's data (closer's HMAC of the user, never the id) |
| `contracts.MetaChannels` | closer | `MetaStatus`, `StartMetaConnect`, `CompleteFacebook`, `CompleteWhatsApp`, `ResubscribeMeta`, `CheckMetaTokens`, `DisconnectMeta`, `SimulateMetaInbound` — Meta one-click connect behind connect's `/v1/connect/meta/*`; no method returns a token (2026-12-04) |
| `contracts.MetaPrivacy` | closer | `MetaUserHash(appScopedUserID)`, `MetaDataDeletions(MetaDataDeletionQuery)` — Meta data deletion requests for connect and ops (no tenant argument: platform-wide reads, ids and counters only) |
| `contracts.MetaSealedSecrets`, `contracts.PaymentsSealedSecrets` | closer, payments | `RewrapSealed() (SealedRewrap, error)` (both are `contracts.SealedSecrets`) — re-seal the module's vault-sealed values under the current key, for `connect.rewrap_secrets` (platform-wide, no tenant argument) |
| `contracts.APIKeyDirectory` | identity | `WorkspaceAPIKeys(tenantID) ([]APIKeySummary, error)` — name, prefix, scopes, roles, creator, last use, revocation; never the secret (ops, 2026-12-05) |
| `contracts.Academy` | edu | owlEDU authoring port, used by ops for platform administrators only (the caller authorises; no `tenantID`): `ListCourses`, `GetCourse`, `CreateCourse` / `UpdateCourse` / `DeleteCourse`, `GetLesson`, `CreateLesson` / `UpdateLesson` / `DeleteLesson`, `ReorderCourses`, `ReorderLessons`, `Stats`, `InstallStarter(overwrite)` — global bilingual content; deleting content with progress is refused (`409 has_progress`) (ADR-0023, D-674) |
| `contracts.Notifier` | notify | `Notify(tenantID, Notice{Template, Audience ("owners" \| "user" \| "email"), UserID, Email, Name, Data, DedupeKey}) (NoticeResult{Queued, Skipped}, error)` — Owletly's own email and, where people opted in, SMS from notify's reviewed bn / en templates, with their preferences, quiet hours, opt-outs and rate limits applied; resolved lazily, and a caller never fails its own work when notify is absent or refuses (ADR-0026, 2026-12-07) |
| `contracts.Invitations` | notify | `SendInvitation(tenantID or uuid.Nil, Invitation{Kind, Email, Name, WorkspaceName, TemporaryPassword}) (InvitationResult{Sent, Channel}, error)` — identity's sign-in invitations, password and two-step resets; the one-time password is never serialised, and when the answer is `Sent=false` identity shows it once to the person who created the account (A-27) |
| `contracts.FeedbackDesk` | notify | `ListFeedback(FeedbackQuery)`, `GetFeedback(id)`, `TriageFeedback(id, FeedbackTriage)`, `FeedbackScreenshot(id)` — every workspace's in-app feedback and its triage, for ops (A-19, D-1127) |

All port methods take `ctx context.Context` and `tenantID uuid.UUID` as the first two arguments. The platform-wide reports `Billing.Revenue` and `Billing.TaxSummary`, the global-content port `Academy` and notify's `FeedbackDesk` are the exceptions: the reports read every tenant's invoices for platform administrators only (ADR-0022), `Academy` acts on content shared by all workspaces, `FeedbackDesk` reads the reports of every workspace, and in each case the caller (ops) must authorise (for `FeedbackDesk` it also audits the read, as for `ConnectOps`).
`contracts` also hosts shared value types (`OrderStatus`, `Channel`, `Line`, `NormalizePhone`, `Address`).

**Order lifecycle (sales, binding):**
`draft → pending_verification → (voice_confirming | advance_required) → ready_for_dispatch → dispatched →
delivered | refused | returned`; plus `cancelled` from any pre-dispatch state. `confirmed` timestamp set on leaving draft.
Transitions are validated by a state machine in `sales`; every transition emits `sales.order.<status>`.
Marketplace orders the channel ships itself (ADR-0025, `source.marketplace.fulfilled_by_channel`): the merchant may not
move them to `dispatched` or `delivered` nor attach tracking (409 `channel_fulfilled`); connect moves them through the
`Orders` port from the channel's statuses.

## 8. Integrations (`internal/integrations/<kind>`)

Each kind defines a provider interface, a **simulator** (default in dev/test; deterministic, records calls in
memory or `platform`-agnostic tables owned by the consuming module), and live adapters that call real APIs:

| Kind | Live adapters | Interface highlights |
|---|---|---|
| `courier` | steadfast, pathao, redx | `CreateParcel`, `Track`, `CustomerHistory(phone)` |
| `wallet` | bkash (tokenized checkout), nagad | `CreatePayment`, `ExecutePayment`/`Verify`, webhook parse |
| `telephony` | sip/pstn gateway (generic HTTP) | `PlaceCall(CallRequest)`, result webhook parse |
| `channel` | messenger, instagram, whatsapp (Cloud API); Meta connect onboarding (Facebook Login for Business, WhatsApp Embedded Signup v4; ADR-0025) | `VerifySignature`, `ParseWebhook`, `Send`, `PrivateReply(commentID)`; `MetaGraph` (`ExchangeCode`, `LongLived`, `DebugToken`, `Pages`, `SubscribePage`, `PhoneNumbers`, `SubscribeWABA`, `RegisterPhone`) |
| `ads` | meta marketing API; Meta Conversions API (ADR-0025) | `Spend(adAccount, from, to)` per campaign/ad; `SendEvents` (CAPI, hashed customer data, `event_id` dedup) |
| `brain` | owletly-brain HTTP | `Understand`, `Reply`, `Embed`, `VoiceScript` (+ local heuristic fallback) |
| `payment` (owner `payments`; `billing` also uses it) | bkash (wraps the `wallet` kind's tokenized-checkout client), nagad (wraps the wallet kind's Nagad client; no refund API: manual refunds), sslcommerz (the merchant's own store; the Bangladesh card contingency, **dormant**, v0.4: raw HTTPS, hosted redirect only, notifications are hints verified through its Order Validation API), stripe (raw HTTPS: Checkout Sessions, Billing, Connect onboarding of the merchant's own full account, no application fee) | `CreatePayment` → `Attempt{NextAction{redirect\|none, URL}}`, `Retrieve` (pull-to-verify), `Capture`, `Void`, `Refund`, `ParseWebhook` (signature verified **before** parsing; bKash callbacks are unsigned hints, D-057), `ListSettlements`; Flow A `CreateCustomer`, `CreateSubscriptionCheckout`, `RetrieveSubscription`, `CancelSubscription`, `CustomerPortal`; `Capabilities{AuthCapture, Recurring, ThreeDS, RefundPartial, Currencies, …}`; idempotency keys `owletly:<tenant>:<purpose>:<ref>:<attempt>[:<op>]`; Connect onboarding via `payment.AsAccounts` ([ADR-0021](../adr/0021-payment-providers.md)) |
| `commerce` (owner `connect`) | shopify (GraphQL Admin API 2026-10), woocommerce (REST wc/v3), daraz (Open Platform), amazon (SP-API: Orders v2026-01-01, Listings, FBA Inventory, Finances), whop (API v1, Api-Version-Date pinned), google_merchant (Merchant API v1), aliexpress (dropshipping); meta_catalog by the Meta engineer | `Provider{Account, ListListings, UpsertListing (Category, Attributes, CheckoutURL), SetListingStatus, SetInventory, GetInventory, ListOrders, GetOrder, CreateFulfillment, ListPayouts, SearchOffers, GetOffer, PlaceSourcingOrder, GetSourcingOrder, Revoke}` gated by declared `Capabilities`; `Authorizer{AuthorizeURL, Exchange, Refresh}` (OAuth 2.0 / 2.1 + PKCE, key grant); `WebhookVerifier` (raw body, constant time, replay window; `WebhookRequest.ClientID`); optional `WebhookRegistrar.EnsureWebhooks` and `PrivacyDecoder`; per-connection `Config.Settings` / `Region` from `Profile.Settings`; normalised types with integer minor units (`ExternalOrder.Tax`, `ChannelFee`; `Listing.Issues`; `Variant.ChannelHeld`); one shared simulator plays every profile ([ADR-0025](../adr/0025-owletly-connect-commerce-platforms.md), [`integrations/README.md`](integrations/README.md)) |

`integrations.Hub` selects simulator vs live per `OWLETLY_INTEGRATIONS_MODE` and per-tenant module settings.
Credentials are never logged; ops shows them masked. **Official platform APIs only** (ADR-0013, extended to every
platform by ADR-0025 / D-743): no scraping, no automated seller-centre sessions. **Third-party tokens and secrets are
sealed** by `internal/platform/vault` (AES-256-GCM envelope, `OWLETLY_VAULT_KEY` with key ids, previous keys
decrypt-only, a purpose bound to the tenant and record) before they are stored, and are never returned to a client,
logged or put in an event; `connect.rewrap_secrets` re-seals every module's values under a new key (ADR-0025). Payment simulators (one per provider name, mimicking its
capabilities) host a TEST page at `<OWLETLY_PUBLIC_BASE_URL>/pay/sim/<token>` and deliver webhooks signed with a key
derived from `OWLETLY_LINK_SECRET` to `POST /hooks/<owner>/simulator`. Live payment credentials are refused unless
`live_enabled` is set, which happens only after the ADR-0021 counsel items and sandbox run for that rail are closed.

## 9. owletly-brain API (Python, port 8090)

`GET /healthz` · `GET /v1/info` (providers, models) ·
`POST /v1/understand` `{text, locale_hint?, context?}` → `{language: "bn"|"en"|"banglish"|"mixed", normalized_text, intent, confidence, entities{phone?, address?, district?, product_codes[], quantity?, size?, color?}, sentiment}` ·
`POST /v1/reply` `{intent, language, facts{}, persona?}` → `{text, provider}` ·
`POST /v1/embed` `{texts[]}` → `{model, dim: 384, vectors[][]}` ·
`POST /v1/voice/script` `{order{...}, language}` → `{turns[], ssml}` ·
`POST /v1/stt`, `POST /v1/tts` (provider-gated, 501 when unconfigured).
Intents (closed set): `greeting, product_inquiry, price_inquiry, availability, order_intent, provide_phone,
provide_address, confirm_order, cancel_order, order_status, complaint, human_handoff, smalltalk, unknown`.
Deterministic rule-based fallback always works offline; Claude is used when `ANTHROPIC_API_KEY` is set.
**Guardrail:** the LLM never states prices/stock it was not given in `facts`.

## 10. HTTP API conventions

- Base paths: `/v1/{module}/…` (authenticated tenant API), `/public/v1/{module}/…`, `/hooks/{module}/…`,
  `/ops/v1/…` (platform admins only), `/healthz`, `/readyz`, `/metrics` (the last two on `OWLETLY_ADMIN_ADDR` when it is
  set, with `/healthz` on both).
- JSON `snake_case`. Errors: RFC 9457 `application/problem+json` `{type, title, status, detail, code, errors?}`.
- Auth: `Authorization: Bearer <jwt>` (claims `sub`, `tid` tenant, `roles`, `pa` platform-admin bool) or
  `Authorization: Bearer owletly_sk_<...>` API keys. Tenant always comes from the credential, never from the URL/body.
- Pagination: `?limit=` (default 50, max 200) & `?cursor=` (opaque) → `{data: [...], next_cursor}`.
- `POST` that creates resources honours `Idempotency-Key` (stored in `platform.idempotency_keys`, 24h). A response
  carrying a secret shown once (API key, webhook signing secret, session token, temporary password) calls
  `httpx.NoReplay(w, r)`: `Cache-Control: no-store`, its body is never stored, and a repeat answers
  `409 idempotent_secret_not_replayable` (2026-12-05).
- Module guard middleware returns `403 module_disabled` when the tenant has the module off and
  `503 module_killed` when a kill switch is engaged.
- RBAC: `httpx.Require("books.journal.post")`. Roles: `owner` (all), `admin`, `accountant`, `sales`,
  `warehouse`, `marketer`, `viewer` (read-only). Role→permission map in `identity`.

## 11. Ops control plane (`/ops/v1`, module `ops`, app `apps/ops`)

Manifest-driven: the ops UI renders every module generically from its manifest, plus custom panels.
Required endpoints: `GET modules` (manifests + health + enablement counts), `GET modules/{id}`,
`GET/PUT modules/{id}/settings?tenant_id=` (JSON-Schema validated, audited), `GET/PUT flags`,
`POST modules/{id}/actions/{key}` (audited; dangerous actions require `confirm: true`),
`POST/DELETE modules/{id}/kill-switch`, `GET/PUT tenants`, `PUT tenants/{id}/modules/{module}`,
`GET jobs`, `POST jobs/{id}/retry`, `GET outbox` (lag, failures), `POST outbox/replay`, `GET events/recent`,
`GET audit`, `GET/POST/PATCH incidents`, `GET kb` + `GET kb/*path` (read-only markdown from `OWLETLY_KB_DIR`),
`GET system` (versions, uptime, db/nats/redis/brain status), `GET metrics/summary`.

## 12. Knowledge base rules (`kb/`)

- `kb/README.md` — index. `kb/adr/NNNN-title.md` — MADR format, numbered, immutable once Accepted (supersede, don't edit).
- `kb/decisions/decision-log.md` — one line per smaller decision: date · decision · rationale · link.
- `kb/architecture/` — this contract, overview (C4), module docs (`modules/<id>.md`), data model, event catalog.
- `kb/logbook/bugs.md` — **every bug found** (including by tests/review): `BUG-NNNN · date · module · severity · symptom · root cause · fix · status`.
- `kb/logbook/incidents/INC-NNNN-slug.md` — blameless incident reports (template in `kb/logbook/incidents/TEMPLATE.md`).
- `kb/changelog.md` — Keep-a-Changelog format.
- `kb/runbooks/` — how to operate each subsystem.
Whoever changes behaviour updates the KB in the same change.

## 13. Quality bar

- Go: `go vet ./...` clean, `gofmt`, unit tests for domain logic (state machines, pricing, scoring, ledger
  balancing, parsers), integration tests behind `OWLETLY_TEST_DATABASE_URL` using `testkit.NewDB(t, modules...)`
  which creates an isolated throw-away database per test package.
- Python: `pytest` green, type hints, ruff-clean.
- Frontend: `tsc --noEmit` clean, `vite build` succeeds, vitest for logic.
- Security: parameterised SQL only; webhook signatures verified (HMAC-SHA256, constant-time compare);
  public links signed & expiring; secrets never logged; RLS on every tenant table.
