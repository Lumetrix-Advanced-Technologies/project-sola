# s●la — the AI-native business operating system

Sola is an ERP + CRM hybrid for conversation-driven, cash-on-delivery social commerce, built
Bangladesh-first. It competes with Odoo on breadth (books, stock, sales, CRM) and aims to win on AI selling,
COD fraud defence, live commerce and operations.

> **Status: v0.2 Payments (2026-12-02) on top of Genesis v0.1 (2026-11-28).** One event spine runs a shopper's chat message through quote, order,
> risk check, courier, delivery or refusal and the ledger, for every product in the family, on a laptop against
> deterministic simulators. v0.2 adds online payments: shoppers pay merchants by **bKash in Bangladesh** (cash on delivery stays the default) or
> **by card through Stripe elsewhere**, and merchants pay Sola for their plan the same way ([payments quickstart](#payments-quickstart-simulator-mode) below).
> **Nothing is deployed, no real provider has been called and no real money can move.** Every external integration
> (Meta, couriers, bKash, Stripe, Nagad, telephony, Meta Ads) is a simulator, or a live adapter tested only
> against local fakes; live payments are gated on legal review and a recorded sandbox run, and production deployment is blocked by [BUG-0015](kb/logbook/bugs.md).
> What exists and what does not: [changelog](kb/changelog.md) · [roadmap status](kb/product/roadmap.md).

| Product | Modules | What it does |
|---|---|---|
| **sola** (platform) | `identity`, `ops`, `payments`, `billing` | workspaces, users, roles, API keys, the operations control plane; online payments from shoppers to merchants (`payments`) and merchants' Sola subscriptions (`billing`) |
| **sola books** | `books` | double-entry ledger, VAT, invoices, payments, bank reconciliation, reports |
| **sola stock** | `stock` | catalog, seasonal pricing, warehouses, reservations, purchasing |
| **sola closer** | `crm`, `sales`, `closer`, `checkout` | contacts, orders and returns, AI sales agent and omnichannel inbox, mobile checkout |
| **sola shield** | `shield` | COD fraud scoring (SRS-2), Bengali voice confirmation, advance fees, courier dispatch |
| **sola live** | `live` | live-stream selling with timed stock locks |
| **sola pulse** | `pulse` | ad attribution and net realised profit |
| **sola try** · **sola play** | `try`, `play` | 3D / AR product viewers · spin-and-scratch games and vouchers |

## Quickstart

Prerequisites: Docker with Compose v2, Go 1.27, Node 22+ with npm, Python 3.12+. A laptop with 8 GB of RAM is enough
if you start Redis and NATS only when you need them ([local-dev runbook](kb/runbooks/local-dev.md)).

```bash
cp .env.example .env      # dev defaults (fake secrets; sola-core refuses them when SOLA_ENV=prod)
make up                   # postgres+pgvector :55432, redis :56379, nats :54222 (monitor :58222)
make migrate              # platform schema, then every module in dependency order (43 migrations)
make seed                 # demo workspace "Dhaka Threads Ltd." (idempotent)
make run                  # sola-core API + workers on :8080
```

In other terminals:

```bash
make brain-venv brain-run          # sola-brain on :8090 (works offline; optional ANTHROPIC_API_KEY)
make web-install                   # npm install for all workspaces
make web-dev-console               # merchant workspace   http://localhost:5173
make web-dev-ops                   # operations console   http://localhost:5174
make web-dev-checkout              # public checkout      http://localhost:5175
```

Check it is alive and sign in as the demo owner:

```bash
curl -s localhost:8080/readyz     # postgres, nats, redis (critical) and brain (non-critical)
curl -s -X POST localhost:8080/public/v1/identity/auth/login \
  -H 'content-type: application/json' \
  -d '{"email":"owner@dhakathreads.test","password":"sola-dev-password"}'   # returns access_token
```

### Ports and demo logins

| Service | Port | Open |
|---|---:|---|
| sola-core (API, `/public`, `/hooks`, `/ops/v1`) | 8080 | `/healthz`, `/readyz`, `/metrics` |
| sola-brain | 8090 | `/healthz`, `/v1/info` |
| console · ops · checkout (Vite dev) | 5173 · 5174 · 5175 | the pages |
| PostgreSQL · Redis · NATS (+ monitor) | 55432 · 56379 · 54222 (58222) | `make psql` |

Demo workspace **Dhaka Threads Ltd.** (password `sola-dev-password`, set by `SOLA_SEED_PASSWORD`; **dev only**):

| Login | Role | Use it in |
|---|---|---|
| `owner@dhakathreads.test` | owner | console |
| `accounts@dhakathreads.test` | accountant | console (books) |
| `sales@dhakathreads.test` | sales | console (closer, orders) |
| `warehouse@dhakathreads.test` | warehouse | console (stock) |
| `ops@sola.local` | platform administrator | ops console (`/ops/v1`) |

Other commands: `make help` (all targets) · `make modules` (manifests) · `make migrate-status` · `make test` (Go unit and
integration tests, needs `make up`) · `make test-unit` · `make brain-test` · `make web-test` · `make web-typecheck` ·
`make web-lint` · `make web-build` · `make vet` · `make fmt` · `make down` (keeps volumes).

## Payments quickstart (simulator mode)

Two money flows, one provider port, and the **country pack** of a workspace picks the rail ([overview §10.7](kb/architecture/overview.md), [ADR-0021](kb/adr/0021-payment-providers.md)):

| Workspace country | Shoppers pay the merchant (Flow B) | The merchant pays Sola (Flow A) |
|---|---|---|
| Bangladesh (`BD`) | cash on delivery (default) or the merchant's own bKash account | a BDT invoice with a bKash pay link each cycle |
| any other country | card (Visa, Mastercard) through Stripe-hosted Checkout, into the merchant's own Stripe account | Stripe Billing subscription in USD (AUD for Australia) |

With `SOLA_INTEGRATIONS_MODE=simulator` (the default in `.env.example`) nothing leaves your machine: every provider is a simulator whose hosted page is a clearly labelled **TEST page**
(`http://localhost:5175/pay/sim/<token>`, buttons Approve, Decline, Cancel). The demo workspace is on the Bangladesh pack with bKash already enabled and the Growth plan paid up.

**1. A shopper pays by bKash** (needs `make run` and `make web-dev-checkout`):

```bash
API=localhost:8080
TOKEN=$(curl -s -X POST $API/public/v1/identity/auth/login -H 'content-type: application/json' \
  -d '{"email":"owner@dhakathreads.test","password":"sola-dev-password"}' | jq -r .access_token)
PRODUCT=$(curl -s -H "authorization: Bearer $TOKEN" "$API/v1/stock/products?limit=1" | jq -r '.data[0].id')
curl -s -X POST $API/v1/checkout/links -H "authorization: Bearer $TOKEN" -H 'content-type: application/json' \
  -d "{\"cart\":[{\"product_id\":\"$PRODUCT\",\"qty\":\"1\"}],\"channel\":\"messenger\"}" | jq -r .url      # http://localhost:5175/o/<token>
```

Open the printed link, fill the form and choose **Pay now with bKash** (cash on delivery stays the default choice), submit, press **Approve** on the TEST page: you land on the order page, paid and confirmed.
In the console (`make web-dev-console`, `http://localhost:5173`, log in as `owner@dhakathreads.test`) open **Payments** for the transaction, its fee and the **Refund** button; **Books** shows
Dr bKash merchant wallet / Cr customer advances. Decline or Cancel instead to see the retry and cash-on-delivery fallback.

**2. The merchant pays Sola.** Console → account menu → **Plan & billing** (`/billing`): the plan, the next invoice and its pay link, Choose a plan, Sola invoices. Buying a plan opens the TEST page. In the ops console
(`http://localhost:5174`, `ops@sola.local`) open Tenants → Dhaka Threads Ltd. → the billing panel; the overview shows MRR. To watch dunning and suspension: ops → Modules → billing → Actions → `billing.run_dunning`
with a future `as_of` on a workspace with an unpaid invoice (refused in production); `billing.mark_invoice_paid`, `billing.void_invoice` and `billing.reactivate_tenant` are the manual levers
([runbook §10](kb/runbooks/payments.md)).

**3. The international rail.** Sign up a workspace outside Bangladesh and open its payments providers (a new dev workspace, so it adds a tenant to your local database):

```bash
curl -s -X POST $API/public/v1/identity/auth/signup -H 'content-type: application/json' \
  -d '{"tenant_name":"Bondi Threads","slug":"bondi-threads","email":"owner@bondi.test","password":"a-long-dev-password","name":"Founder","country":"AU"}' | jq -r .access_token
# with that token: GET /v1/payments/providers          → stripe is the default and bKash is "not_in_country_pack"
#                  POST /v1/payments/providers/stripe/connect → an onboarding_url (the TEST page): approve, then enable Stripe
```

Once Stripe is enabled and ready, that workspace's checkout offers card payments (never bKash); until then it falls back to cash on delivery. Its plan is billed in AUD through Stripe.

**What is real and what is not.** The bKash and Stripe adapters are complete against the providers' documented HTTP APIs and tested against local fakes (forged, expired and replayed webhooks, idempotency, refunds,
disputes, payouts), but **no real or sandbox account has been used**, no card number ever reaches Sola (Stripe-hosted pages only) and live credentials are refused by four switches that are off. Going live needs the legal
review items in ADR-0021 and a recorded sandbox run: [`kb/runbooks/payments.md`](kb/runbooks/payments.md) (enable bKash, connect Stripe, webhooks and secrets, reconciliation, refunds, disputes, kill flags, billing operations).
Payment code lives in `services/core/internal/integrations/payment`, `internal/modules/payments`, `internal/modules/billing` and `internal/platform/countrypack`; tests: `go test ./internal/integrations/payment/... ./internal/modules/payments/... ./internal/modules/billing/...`
(with `make up` running for the database tests).

## Architecture at a glance

```mermaid
flowchart LR
    subgraph web["apps (React + Vite)"]
        console["console :5173"]
        ops["ops :5174"]
        checkout["checkout :5175"]
    end
    core["sola-core :8080<br/>Go modular monolith<br/>15 modules, api + worker"]
    brain["sola-brain :8090<br/>Python FastAPI"]
    pg[("PostgreSQL 17 + pgvector<br/>schema per module, forced RLS")]
    nats[["NATS JetStream<br/>transactional outbox"]]
    ext["providers<br/>Meta, couriers, bKash, Stripe, Nagad,<br/>telephony, Meta Ads<br/>(simulators by default)"]
    console --> core
    ops --> core
    checkout --> core
    core --> pg
    core <--> nats
    core --> brain
    core -.-> ext
```

* **One Go binary, fifteen modules** (`identity`, `ops`, `payments`, `billing`, `books`, `stock`, `crm`, `sales`, `checkout`, `shield`, `closer`, `live`, `pulse`, `try`, `play`).
  A module owns its Postgres schema and its migrations, never imports another module, and talks to others through typed ports
  (`internal/contracts`) and events ([ADR-0002](kb/adr/0002-go-modular-monolith.md)).
* **Tenancy by row-level security**: every tenant table has `tenant_id` and *forced* RLS; the runtime role is not a superuser
  ([ADR-0003](kb/adr/0003-postgres-schema-per-module-forced-rls.md)). 142 tables, 43 migrations.
* **Events through a transactional outbox** to NATS JetStream with idempotent consumers: 144 event types
  ([ADR-0005](kb/adr/0005-transactional-outbox-nats-jetstream.md), [catalog](kb/architecture/event-catalog.md)).
* **Money is integer minor units**, the ledger is immutable and balanced by a database trigger
  ([ADR-0007](kb/adr/0007-money-integer-minor-units.md), [ADR-0008](kb/adr/0008-immutable-double-entry-ledger.md)).
* **Integrations are ports with simulators first**: `SOLA_INTEGRATIONS_MODE=simulator` (the default) makes a real outbound call impossible
  ([ADR-0012](kb/adr/0012-integration-ports-and-simulators.md)).
* **Everything is operable from the ops console** without module-specific UI: settings, flags, actions, kill switches, tenants, jobs, events, audit,
  incidents, maintenance mode and this knowledge base ([ADR-0014](kb/adr/0014-manifest-driven-ops-control-plane.md)).
* **sola-brain** understands Bengali, English and Banglish, answers only with facts from the catalog, and works with no API key
  ([ADR-0011](kb/adr/0011-sola-brain-ai-service.md)).

Details: [architecture overview](kb/architecture/overview.md) (§10 is the as-built state) · [data model](kb/architecture/data-model.md).

## Repository map

| Path | What is in it |
|---|---|
| `services/core/` | **sola-core**: Go API and workers; `cmd/sola` (CLI), `cmd/sola-core` (server), `internal/platform` (kernel), `internal/contracts` (ports), `internal/integrations` (providers + simulators), `internal/modules/<id>` (the 15 modules). Guide: [`services/core/README.md`](services/core/README.md) |
| `services/brain/` | **sola-brain**: Python FastAPI NLU, replies, embeddings and voice scripts. Guide: [`services/brain/README.md`](services/brain/README.md) |
| `apps/console` | merchant workspace (every product) |
| `apps/ops` | operations control plane |
| `apps/checkout` | public mobile pages: checkout, advance fee, order status, play, try |
| `packages/ui`, `packages/sdk` | design system on brand tokens, typed API client |
| `brand/` | logo family, source art, `tokens.json` ([`brand/README.md`](brand/README.md)) |
| `kb/` | the knowledge base: contract, ADRs, decisions, logbook, runbooks, PRD and roadmap |
| `docker-compose.yml`, `Makefile`, `.env.example` | local infrastructure, developer tasks, dev configuration |
| `Project SOLA Draft.docx`, `Project SOLA PRD v2.docx` | the original PRD (v1) and the Word edition of PRD v2 |

## Knowledge base

Start with the [KB index](kb/README.md) (a reading order for new engineers and a map of every file).

* **Binding spec:** [architecture contract](kb/architecture/00-architecture-contract.md) · [Shield Risk Score v2](kb/architecture/fraud-scoring.md)
* **Architecture:** [overview](kb/architecture/overview.md) · [data model](kb/architecture/data-model.md) · [event catalog](kb/architecture/event-catalog.md) · [security](kb/architecture/security.md) · [AI](kb/architecture/ai.md) · [module documents](kb/architecture/modules/README.md)
* **Decisions:** [ADRs](kb/README.md#3-adr-index) (including the accepted [payment rails ADR-0021](kb/adr/0021-payment-providers.md)) · [decision log](kb/decisions/decision-log.md) · [changelog](kb/changelog.md)
* **Operating it:** [local dev](kb/runbooks/local-dev.md) · [migrations](kb/runbooks/migrations.md) · [jobs](kb/runbooks/jobs.md) · [outbox and events](kb/runbooks/outbox-and-events.md) · [kill switches](kb/runbooks/kill-switch.md) · [simulators and live mode](kb/runbooks/integrations-simulator.md) · [payments and billing](kb/runbooks/payments.md) · [incident response](kb/runbooks/incident-response.md)
* **Product:** [PRD v2](kb/product/prd-v2.md) · [roadmap](kb/product/roadmap.md) · [evaluation of v1](kb/product/evaluation-v1.md) · [competitive analysis vs Odoo](kb/product/competitive-analysis-odoo.md) · [glossary](kb/product/glossary.md)
* **Quality:** [bug log](kb/logbook/bugs.md) · [incidents](kb/logbook/incidents/README.md) · [brand guidelines](kb/brand/brand-guidelines.md)

Whoever changes behaviour updates the KB in the same change ([contract §12](kb/architecture/00-architecture-contract.md)); the review checklist is in
[`kb/README.md`](kb/README.md#5-how-to-contribute). Dev credentials in this repository are deliberately fake and documented in `.env.example`.
