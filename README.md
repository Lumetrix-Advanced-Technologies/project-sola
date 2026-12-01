# s●la — the AI-native business operating system

Sola is an ERP + CRM hybrid for conversation-driven, cash-on-delivery social commerce — built
Bangladesh-first. It competes with Odoo on breadth (books, stock, sales, CRM) and wins on AI selling,
COD fraud defence, live commerce and operations.

| Product | Modules | What it does |
|---|---|---|
| **sola** (platform) | `identity`, `ops` | workspaces, users, roles, API keys, operations control plane |
| **sola books** | `books` | double-entry ledger, VAT, invoices, payments, reports |
| **sola stock** | `stock` | catalog, warehouses, reservations, purchasing |
| **sola closer** | `crm`, `sales`, `closer`, `checkout` | contacts, orders, AI sales agent + omnichannel inbox, mobile checkout |
| **sola shield** | `shield` | COD fraud scoring, Bengali voice confirmation, courier dispatch |
| **sola live** | `live` | live-stream selling with timed stock locks |
| **sola pulse** | `pulse` | ad attribution and net realized profit |
| **sola try** · **sola play** | `try`, `play` | WebAR try-on · in-chat games and vouchers |

## Quickstart

Prerequisites: Docker, Go 1.27, Node 22+, Python 3.12+.

```bash
cp .env.example .env      # dev defaults (fake secrets; refused when SOLA_ENV=prod)
make up                   # postgres+pgvector :55432, redis :56379, nats :54222 (monitor :58222)
make migrate              # platform + every module, in dependency order
make seed                 # demo workspace "Dhaka Threads Ltd." (idempotent)
make run                  # sola-core API + workers on :8080
```

```bash
curl -s localhost:8080/readyz
curl -s -X POST localhost:8080/public/v1/identity/auth/login \
  -H 'content-type: application/json' \
  -d '{"email":"owner@dhakathreads.test","password":"sola-dev-password"}'
```

Demo logins (password `SOLA_SEED_PASSWORD`, default `sola-dev-password` — **DEV ONLY**):
`owner@`, `accounts@`, `sales@`, `warehouse@dhakathreads.test`, and the platform admin `ops@sola.local`.

Other entry points: `make test` (Go unit + integration), `make brain-run` (sola-brain on :8090),
`make web-install && make web-dev-console` (console on :5173; ops :5174; checkout :5175). `make help` lists everything.

## Repository

| Path | |
|---|---|
| `services/core/` | **sola-core** — Go modular monolith (API + workers). Building a module: [`services/core/README.md`](services/core/README.md) |
| `services/brain/` | **sola-brain** — Python FastAPI NLP / RAG / LLM / voice service |
| `apps/console`, `apps/ops`, `apps/checkout` | merchant workspace, operations control plane, public checkout |
| `packages/ui`, `packages/sdk` | design system, typed API client |
| `brand/` | logo family, tokens |
| `kb/` | knowledge base — the source of truth for decisions and docs |

## Knowledge base

- [Architecture contract (binding)](kb/architecture/00-architecture-contract.md) · [overview](kb/architecture/overview.md) · [data model](kb/architecture/data-model.md) · [event catalog](kb/architecture/event-catalog.md) · [security](kb/architecture/security.md)
- [ADRs](kb/adr/) · [decision log](kb/decisions/) · [changelog](kb/changelog.md)
- [Runbooks](kb/runbooks/) — [local dev](kb/runbooks/local-dev.md), [migrations](kb/runbooks/migrations.md), [jobs](kb/runbooks/jobs.md), [kill switch](kb/runbooks/kill-switch.md), [incidents](kb/runbooks/incident-response.md)
- [Bug log](kb/logbook/) · [product (PRD)](kb/product/)
