---
status: "accepted"
date: 2026-11-17
decision-makers: ["Platform architect"]
consulted: ["Founders", "Module leads"]
informed: ["All engineers"]
supersedes: ["PRD v1 §System Architecture (microservice topology)"]
tags: [architecture, deployment, go]
---

# ADR-0002: Go modular monolith ("owletly-core") with extractable modules, instead of PRD-v1 microservices

## Context and Problem Statement

PRD v1 (System Architecture §1–2, diagram `kb/product/prd-v1-assets/image1.png`) proposes an
Envoy gateway in front of an event bus with four separately deployed services — "ERP Core Service
(Go)", "AI Sales Agent (Py/Go)", "Fraud & Risk Engine (Go)", "XR Engine Service (Go)" — sharing a
persistence layer. Owletly's scope is wider (books, stock, CRM, sales, closer, checkout, shield, live,
pulse, try, play, ops — 13 modules) and almost every business flow crosses several of them in one
transaction (an order reserves stock, posts to the ledger, gets risk-scored, books a courier). How
should owletly-core be structured and deployed so that a small team can ship a broad, consistent ERP
quickly while keeping the option to scale or split hot spots later?

## Decision Drivers

* **Transactional consistency** across modules (order + reservation + outbox event in one DB tx).
* **Team size and velocity**: a handful of engineers/agents; operational overhead must be minimal.
* **Breadth** comparable to Odoo: many modules that must compose like Odoo apps.
* **Isolation**: modules must not become a big ball of mud; clear ownership per directory/schema.
* **Future extraction**: hot modules (closer webhooks, live comment ingestion) may need independent
  scaling later.
* Local dev must run on a laptop with ~5 GB free RAM.

## Considered Options

* Go modular monolith with strict module boundaries (ports + events + schema-per-module), single binary with roles
* Microservices per PRD v1 (gateway + 4–13 services, shared or per-service DB)
* Python/Django-style monolith (Odoo-like) for everything
* Serverless functions per use-case

## Decision Outcome

Chosen option: **Go modular monolith**, because it gives in-process transactions and one deployable
artefact now, while the module rules (contract §4) preserve the seams needed to extract a module
into its own service later without rewriting callers.

Shape (binding details in contract §2, §4):

* One Go module `github.com/patihash/owletly/core`, one binary `cmd/owletly-core` with roles selected by
  flags: `api` (HTTP), `worker` (jobs, outbox relay, subscribers, module `Starter`s) or `all` (dev).
* Modules live in `internal/modules/<id>/`, expose `New() module.Module`, are registered once in
  `internal/modules/all/all.go`, and are initialised in topological `DependsOn` order.
* **No module imports another module's package.** Cross-module calls go through
  `internal/contracts` port interfaces resolved from `Deps.Ports`, or through events.
* Each module owns one Postgres schema; no cross-schema reads/writes (ADR-0003).
* The AI workload (owletly-brain) is a separate Python service because the ecosystem demands it (ADR-0011).

Extraction path: because callers depend only on `contracts.*` interfaces and events, extracting a
module means (1) implementing the same port with an HTTP/gRPC client adapter, (2) moving its schema
to its own database, (3) switching its subscriptions to NATS durable consumers (already the
transport — ADR-0005). The trigger for extraction is a measured need (independent scaling, release
cadence or blast-radius isolation), recorded in a new ADR.

> **Update 2026-12-28** (hosting-topology audit MOD-1, MOD-11, MOD-14; [ADR-0034](0034-front-end-and-back-end-hosted-apart.md)).
> As built, the path above holds only for a module outside the transaction cluster. Fifteen ports are called inside the
> caller's own transaction (`db.WithTx`; [overview §10.3.1](../architecture/overview.md#1031-transaction-coupled-ports-hosting-topology-mod-1-adr-0034),
> kept current by a test): `Orders`, `Inventory`, `Catalog`, `Ledger`, `Links`, `Vouchers` and others tie sales, stock,
> books, checkout, play, pos, live, shield and connect to one database transaction. An HTTP or gRPC adapter for one of
> them would lose that atomicity: step (1) also needs a saga, a hold or an outbox posting in its place. Step (2) is not
> possible either: every schema has foreign keys to `platform.tenants`, and the outbox and job tables are shared. Books
> in particular is called in-transaction by connect and pos. ADR-0034 keeps the backend one process group for now; the
> front end is what is hosted apart.

### Consequences

* Good, because an order, its stock reservation, its ledger posting request and its outbox event can
  commit atomically — no sagas needed for the core quote-to-cash path.
* Good, because one binary, one CI pipeline, one deploy; local dev is `docker compose up` + `go run`.
* Good, because module boundaries are enforced by package rules and schemas, not by network hops.
* Bad, because a bug in one module can crash the process for all modules (mitigated: panic-recovery
  middleware per request/job/handler, kill switches per module — ADR-0014, and separate `api` /
  `worker` roles so background work cannot starve HTTP).
* Bad, because all modules share one Go dependency graph and release train.
* Bad, because the discipline (no cross-module imports, no cross-schema SQL) must be enforced by
  tooling, not by the network.
* Neutral, because horizontal scaling is by replicating the whole binary per role; fine until one
  module dominates resource use.

### Confirmation

* **Import-boundary check** (CI): `go list -deps` per module package must not contain another
  `internal/modules/<other>` package; implemented as a test in `internal/modules/all` (or a
  `scripts/check-imports` step) that fails the build.
* **Schema-boundary review**: SQL in `internal/modules/<id>/store.go` may only reference
  `<id>.*` and `platform.*` functions explicitly allowed (e.g. `platform.enable_tenant_rls`). Reviewed
  in PRs; a grep-based lint (`<other_module>\.` in SQL strings) is planned.
* `owletly modules` CLI prints the resolved dependency order and fails on cycles.
* Load test before GA: p95 API latency under representative mixed load with `api` and `worker` roles
  deployed separately.

## Pros and Cons of the Options

### Go modular monolith

* Good, because ACID transactions across modules in one process.
* Good, because lowest operational cost (one artefact, one DB cluster, one bus).
* Good, because Go gives low-latency concurrency for webhooks and live-comment bursts (PRD rationale kept).
* Good, because seams (ports/events/schemas) keep extraction possible.
* Bad, because shared failure domain and release train.

### Microservices per PRD v1

* Good, because independent scaling and deploys; strong isolation.
* Bad, because every quote-to-cash step becomes a distributed transaction (sagas, compensations,
  idempotency on every hop) before we have a single paying merchant.
* Bad, because PRD v1 still shared one persistence layer, which gives the coupling of a monolith with
  the latency and failure modes of a distributed system.
* Bad, because operational overhead (service mesh, per-service CI/CD, tracing) is out of proportion
  to team size.

### Python/Django monolith (Odoo-like)

* Good, because closest to Odoo's model; rich ORM and admin.
* Bad, because weaker concurrency for webhook/live-comment ingestion; GIL-bound CPU work.
* Bad, because we would compete with Odoo on Odoo's home turf rather than on performance/AI-native design.

### Serverless functions

* Good, because zero idle cost and automatic scaling.
* Bad, because cold starts on chat/live paths, no in-process transactions, vendor lock-in, and poor
  fit for long-lived NATS consumers and background loops.

## More Information

* Contract §2 (repository layout), §4 (module system), §7 (ports).
* Module dependency graph: `kb/architecture/overview.md` §4; decision D-027.
* Related: ADR-0003 (schemas/RLS), ADR-0005 (events), ADR-0006 (jobs), ADR-0011 (owletly-brain),
  ADR-0014 (ops control plane), ADR-0018 (edge).
* Revisit when: a single module consumes > 50 % of CPU/DB time, or a module needs a release cadence
  incompatible with the rest.
