# Onboarding — Cheat sheet

> Status: **Living** · Owner: Architecture · Created 2026-12-18 · Last reviewed 2026-12-19 · Checked against the
> `Makefile`, `package.json`, `.env.example`, `docker-compose.yml`, `services/core/cmd` and the seed on 2026-12-18 ·
> Start with: [onboarding start page](README.md) · Step by step: [set up your machine](setup.md) · Detail:
> [local-dev runbook](../runbooks/local-dev.md)

One page to keep open while you work, not to read through. Every section links to the document that owns the detail.
If a command here disagrees with `make help` or `go run ./cmd/owletly --help` (from `services/core`), those are right:
fix this page.

Contents: 1 Start, stop, reset · 2 Ports and URLs · 3 Dev logins (development only) · 4 Everyday commands ·
5 Gates before a pull request · 6 Environment · 7 Simulator outcomes · 8 Database recipes ·
9 Where to find things · 10 The ten questions newcomers ask

---

## 1. Start, stop, reset

From the repository root ([setup](setup.md) §3 to §8, [local-dev](../runbooks/local-dev.md) §4 to §6):

```bash
cp .env.example .env        # once; dev defaults, fake secrets (refused when OWLETLY_ENV=prod)
make up                     # Postgres, Redis, NATS (docker compose up -d --wait)
make migrate                # apply pending migrations
make seed                   # demo workspace "Dhaka Threads Ltd." (idempotent; development only)
npm ci                      # once, at the root: every workspace from the lockfile (not next to a Go build)
make run                    # owletly-core on :8080, role all (API + workers); first build takes a few minutes
make brain-venv brain-run   # optional: owletly-brain on :8090
npm run dev:console         # merchant console :5173 (one terminal per app)
npm run dev:ops             # Owletly ops :5174
npm run dev:checkout        # shopper pages :5175
```

Small machine: no `.env`, and `docker compose up -d --wait postgres` only. The compiled defaults run without NATS,
Redis and the brain (D-040).

| Goal | Command |
|---|---|
| Is it alive? | `curl -s localhost:8080/readyz`: `ok`, or `degraded` when only the optional brain is off; "connection refused" while `make run` still compiles |
| Containers and logs | `make ps`, `make logs` |
| Stop, keep the data | `make down` |
| Fresh database (deletes this project's volumes only) | `docker compose down -v`, then `make up migrate seed` |
| Who holds a port? | `ss -ltnp` and look for `:8080` or `:55432` (macOS: `lsof -nP -iTCP:8080 -sTCP:LISTEN`) |
| Remove workspaces `make e2e` left behind (dev, or a disposable copy, only) | `cd services/core && go run ./cmd/owletly dev prune-e2e --dry-run`, then without `--dry-run` |

Never run `docker volume prune` or `docker system prune --volumes` on a shared Docker host: they delete other
projects' volumes ([local-dev](../runbooks/local-dev.md) §9). Something fails: [setup](setup.md) §14 and
[local-dev](../runbooks/local-dev.md) §10.

## 2. Ports and URLs

The core ports are fixed by D-025 and the same in every document and default; the site and the demo use their own.

| What | Port | URL or detail |
|---|---:|---|
| owletly-core API | 8080 | `/healthz`, `/readyz`, `/metrics`; `/v1/<module>/…` (signed in), `/public/v1/<module>/…`, `/hooks/<module>/…`, `/ops/v1/…` (platform operators) |
| owletly-brain | 8090 | `/healthz`, `/v1/info` |
| Merchant console | 5173 | `http://localhost:5173` (`npm run dev:console`) |
| Owletly ops | 5174 | `http://localhost:5174` (`npm run dev:ops`); the KB is under **Knowledge Base** |
| Shopper pages | 5175 | `http://localhost:5175` (`npm run dev:checkout`): checkout links `/o/<token>`, the payment simulator's TEST page `/pay/sim/<token>` |
| owletly.com site | 5176 | `npm run dev:site` ([web hosting](../runbooks/web-hosting.md)) |
| Shareable static demo | 8765 | `npm run demo:build && npm run demo:serve` ([demo](../runbooks/demo.md)) |
| PostgreSQL 17 + pgvector | 55432 | user `owletly`, password `owletly`, database `owletly` (development only); `make psql` |
| Redis (optional) | 56379 | |
| NATS (optional) | 54222 | monitoring `http://localhost:58222/jsz?streams=true` |

The Vite dev servers proxy API calls to `http://localhost:8080` (set `OWLETLY_API_URL` to point elsewhere).

## 3. Dev logins (development only)

Created by `make seed` in the demo workspace **Dhaka Threads Ltd.** (slug `dhaka-threads`). The password of all five is
`owletly-dev-password`, the value of `OWLETLY_SEED_PASSWORD`. It is **development only** and public on purpose; the
seed refuses `OWLETLY_ENV=prod`. Never reuse it anywhere real.

| Login | Role | Use it in |
|---|---|---|
| `owner@dhakathreads.test` | owner | console: every product, plan and billing, checkout settings |
| `accounts@dhakathreads.test` | accountant | console: books |
| `sales@dhakathreads.test` | sales | console: orders, inbox, contacts |
| `warehouse@dhakathreads.test` | warehouse | console: stock, dispatch |
| `ops@owletly.local` | platform operator | Owletly ops and `/ops/v1` |

Source: [local-dev](../runbooks/local-dev.md#7-demo-logins) §7 and the root [README](../../README.md).

## 4. Everyday commands

**The CLI** (from `services/core`; the full list is `go run ./cmd/owletly --help`):

```bash
go run ./cmd/owletly modules                 # registered modules: product, tier, version, dependencies, capabilities (also: make modules)
go run ./cmd/owletly migrate status          # every migration file and its state (also: make migrate-status)
go run ./cmd/owletly migrate verify          # exit 1 when an applied file changed on disk (also: make migrate-verify)
go run ./cmd/owletly outbox status           # outbox lag, failures, consumers
go run ./cmd/owletly jobs list --status=dead  # dead jobs; also --kind= --limit= --json
go run ./cmd/owletly-core --role=all         # the server: all, api or worker (make run, run-api, run-worker)
```

**The API as the demo owner and as the operator** (from the root README; needs `jq`):

```bash
API=localhost:8080
TOKEN=$(curl -s -X POST $API/public/v1/identity/auth/login -H 'content-type: application/json' \
  -d '{"email":"owner@dhakathreads.test","password":"owletly-dev-password"}' | jq -r .access_token)
curl -s -H "authorization: Bearer $TOKEN" "$API/v1/stock/products?limit=1" | jq .
OPS=$(curl -s -X POST $API/public/v1/identity/auth/login -H 'content-type: application/json' \
  -d '{"email":"ops@owletly.local","password":"owletly-dev-password"}' | jq -r .access_token)
curl -s -H "authorization: Bearer $OPS" $API/ops/v1/system | jq .
```

Lists answer `{data: [...], next_cursor}` (`?limit=` up to 200, `?cursor=`); errors are `application/problem+json` with
a stable `code` ([contract](../architecture/00-architecture-contract.md) §10).

**The end-to-end suite** against the running stack, simulators only ([e2e](../runbooks/e2e.md) §1):

```bash
make e2e                                  # every scenario
make e2e E2E_RUN=TestQuoteToCash          # one scenario (a regex over test names)
make e2e E2E_RUN='TestPayments|TestBilling'
```

**Pull requests** ([how we work](how-we-work.md) §2): `gh pr list --state open`, `gh pr create --draft --base
feat/alpha`, `gh pr checks --watch`, `gh pr ready`; CI runs on the base branch: `gh run list --branch feat/alpha
--limit 3`.

## 5. Gates before a pull request

Run what matches the files you touched; why each one, and what CI runs: [how we work](how-we-work.md) §4.

```bash
# Day one, and every small change. Go, from services/core
gofmt -l ./internal/modules/sales               # must print nothing (make fmt rewrites)
go vet ./internal/modules/sales/...
export OWLETLY_TEST_DATABASE_URL='postgres://owletly:owletly@localhost:55432/postgres?sslmode=disable'
go test -p 2 ./internal/modules/sales/...       # your module (-p 2 protects RAM)

# The KB rules checked by Go tests: tables render, module index, module docs, counts (no database needed)
go test ./internal/modules/all/ -run 'TestKB|TestGFM|TestReadme|TestModuleIndex|TestModuleDocs'
cd ../.. && npm test -w @owletly/ui -- kb-diagrams   # every Mermaid block in kb/ parses (D-060 types only)

# Web, from the repository root: the workspace you touched
npm run typecheck && npm run lint && npm test -w @owletly/console
git diff --check                                # no whitespace errors

# When the change crosses modules or touches the platform (CI runs these anyway)
make test                                       # all Go packages, unit and integration (needs make up; many minutes)
make e2e                                        # the black-box suite against the running stack (not in CI)
make brain-test                                 # ruff + pytest, if you touched services/brain
make migrate-verify                             # no applied migration edited
```

Then tick the one pull-request checklist: [how we work](how-we-work.md) §5.

## 6. Environment

Every setting starts with `OWLETLY_` and is documented in [`.env.example`](../../.env.example); the compiled defaults
match the compose stack, so a plain checkout runs with nothing set. Full table: [local-dev](../runbooks/local-dev.md)
§3.

| Variable | Value in development | Why you might touch it |
|---|---|---|
| `OWLETLY_ENV` | `dev` | `prod` refuses every dev secret and the seed |
| `OWLETLY_DATABASE_URL` | `postgres://owletly:owletly@localhost:55432/owletly?sslmode=disable` | another database; the pool runs as `owletly_app` |
| `OWLETLY_TEST_DATABASE_URL` | unset by default; `postgres://owletly:owletly@localhost:55432/postgres?sslmode=disable` in `.env.example` | integration tests skip without it |
| `OWLETLY_NATS_URL`, `OWLETLY_REDIS_URL` | empty by default; set in `.env.example` | empty means in-process events and in-memory cache |
| `OWLETLY_BRAIN_URL` | empty by default; `http://localhost:8090` in `.env.example` | empty means the heuristic brain inside core |
| `OWLETLY_INTEGRATIONS_MODE` | `simulator` | keep it; `live` is for production only (D-026) |
| `OWLETLY_SEED_PASSWORD` | `owletly-dev-password` | development only; the seed never resets an existing password |
| `OWLETLY_LOG_FORMAT` | `json` | `text` reads better in a terminal |

Real secrets (`ANTHROPIC_API_KEY` for the brain, provider keys) go in your git-ignored `.env`, never in Git, the KB or
`.env.example` ([security](../architecture/security.md) §7).

## 7. Simulator outcomes

In `simulator` mode most providers decide by the **last digit of the phone number**, so a test or a demo picks its
outcome ([simulators](../runbooks/integrations-simulator.md) §3 has every rule).

| Provider | Last digit 0 to 6 | 7 | 8 | 9 |
|---|---|---|---|---|
| Wallet `ExecutePayment` | completed | failed (`insufficient_balance`) | cancelled | expired |
| Courier customer history | none (0, 1) or good (2 to 6) | mixed | poor | bad |
| Courier delivery, final status | delivered | delivered | delivered | returned |
| Voice confirmation call | confirmed (0 to 4), declined (5), address changed (6) | no answer | busy | failed |

Card and wallet payments through the payments module stop on the TEST page (`/pay/sim/<token>`): a person presses
**Approve**, **Decline** or **Cancel**.

## 8. Database recipes

`make psql` connects as `owletly`, the compose superuser. Superusers bypass row-level security, so you see every
tenant; forced RLS still applies to a table owner that is not a superuser. To see what the application sees, become
its role and pick a tenant (read-only):

```sql
SELECT id, slug, name FROM platform.tenants ORDER BY created_at;   -- the demo is slug 'dhaka-threads'
SET ROLE owletly_app;
SELECT count(*) FROM sales.orders;                                 -- 0: no tenant set, RLS hides everything
SELECT set_config('app.tenant_id', '<tenant id>', false);
SELECT count(*) FROM sales.orders;                                 -- that tenant's orders only
RESET ROLE;
SELECT module, version, name, applied_at FROM platform.schema_migrations ORDER BY applied_at DESC LIMIT 10;
```

More: [migrations](../runbooks/migrations.md) §2 and §5 (the RLS coverage query), [outbox and
events](../runbooks/outbox-and-events.md) §3 (a stuck outbox), [jobs](../runbooks/jobs.md).

## 9. Where to find things

| You need | Look in |
|---|---|
| A module's code | `services/core/internal/modules/<id>/`, laid out as [contract](../architecture/00-architecture-contract.md) §4 rule 3 says: `module.go` (manifest, `Init`), then domain, store, service, HTTP and events files, and `migrations/` ([codebase tour](codebase-tour.md) §3 walks one) |
| The module list | `services/core/internal/modules/all/all.go` (the only shared registration file) |
| A cross-module port | `services/core/internal/contracts/<port>.go` (owner on the first line) |
| The kernel: database, events, jobs, money, HTTP, config, seed, test kit | `services/core/internal/platform/` ([codebase tour](codebase-tour.md) §4) |
| Provider adapters and their simulators | `services/core/internal/integrations/<kind>/` |
| The CLI and the server | `services/core/cmd/owletly/`, `services/core/cmd/owletly-core/` |
| Black-box scenarios | `services/core/e2e/` ([e2e](../runbooks/e2e.md)) |
| The AI service | `services/brain/` ([its README](../../services/brain/README.md), [AI](../architecture/ai.md)) |
| Console screens per module | `apps/console/src/modules/<id>/` |
| Ops, shopper pages, site, demo | `apps/ops/`, `apps/checkout/`, `apps/site/`, `apps/demo/` |
| Design system and API client | `packages/ui/` (`@owletly/ui`), `packages/sdk/` (`@owletly/sdk`) |
| Colours, logos, motion | `brand/tokens.json`, [brand guidelines](../brand/brand-guidelines.md), [motion](../brand/motion.md) |
| Deploy and CI | `deploy/`, `.github/workflows/`, [deploy runbook](../runbooks/deploy.md) |
| A table's columns and owner | [data model](../architecture/data-model.md) |
| An event's payload and consumers | [event catalog](../architecture/event-catalog.md) |
| Why something is the way it is | [ADRs](../README.md#3-adr-index), [decision log](../decisions/decision-log.md) (search for the topic) |
| What went wrong before | [bug log](../logbook/bugs.md) (index in §4), [incidents](../logbook/incidents/README.md) |
| What a word means | [glossary](../product/glossary.md) |
| How to operate a subsystem | [runbooks](../README.md) §2.5 |
| The standing rules | [start page](README.md) §5 |

KB identifiers: `ADR-NNNN`, `D-NNN`, `BUG-NNNN`, `INC-NNNN`; events are `<module>.<entity>.<past_tense_verb>`; dates
are ISO 8601, Asia/Dhaka calendar days ([KB index](../README.md) §4.6).

## 10. The ten questions newcomers ask

**1. The demo password does not work.** The seed never resets an existing user's password, so a database seeded with
another `OWLETLY_SEED_PASSWORD` keeps that one. Check that `make seed` ran against the database `make run` uses; on a
throw-away database, reset it (§1).

**2. My query returns zero rows, but the data is there.** Row-level security: no tenant was set. In Go, use
`db.InTenantTx`; in `psql`, see §8 and [local-dev](../runbooks/local-dev.md#10-troubleshooting) §10. Enrol a new
table with `platform.enable_tenant_rls`, never a hand-written policy (BUG-0017).

**3. I need another module's data.** Call its port in `internal/contracts` through `Deps.Ports`, or subscribe to its
event. Never import its package or query its schema. If no port fits, ask the providing module for one
([contract](../architecture/00-architecture-contract.md) §7).

**4. Where does this constant go?** If an operator might ever need to change it, it is a setting, flag or action in
your module's manifest; Owletly ops renders it automatically ([contract](../architecture/00-architecture-contract.md)
§4 rule 4).

**5. My event never arrived.** Is a worker running (`--role=all` or `worker`)? Look at **Events & Outbox** in Owletly
ops or run `go run ./cmd/owletly outbox status`. A handler that keeps failing is dead-lettered after its last attempt
(eight by default; [outbox and events](../runbooks/outbox-and-events.md) §3 and §4). And was the event published with
`Bus.PublishTx` inside the transaction?

**6. I edited a migration and the column is not there.** An applied file is never re-run; it is reported as
`modified`. Run `make migrate-verify`, restore the applied text from Git and put the change in the next-numbered file
([migrations](../runbooks/migrations.md) §1 and §3, BUG-0094).

**7. Do I need NATS, Redis, the brain or an AI key?** No. Without them core uses in-process events, an in-memory cache
and a local heuristic brain; the brain itself answers offline without any key. Turn them on when your work touches
them.

**8. Could I reach a real provider or move real money?** Not in development. `OWLETLY_INTEGRATIONS_MODE=simulator`
never builds a live adapter (D-026), and live payment credentials are refused until the legal and sandbox gates of
[ADR-0021](../adr/0021-payment-providers.md) close. Owletly never handles buyer money in any mode (D-587).

**9. Something is wrong outside my area, in code or in a document.** Log it in the [bug
log](../logbook/bugs.md#6-how-to-add-a-bug) (or report it, during an open fix round: [how we work](how-we-work.md)
§5) and tell the owner (the module team, or the owner in the document's header). Do not fix another module's
directory in your change. When two documents disagree, the binding one wins (the contract, then accepted ADRs); for a
command, `make help` and `--help` win. Either way the wrong one is a bug to log.

**10. "Owletly" or "owletly"?** Write **Owletly** in running text, titles, pages and invoices (D-1081). Identifiers
stay lower-case (`owletly-core`, `OWLETLY_*`, `@owletly/*`, module ids), product names keep their spelling (owlERP,
owlKEEPER, owlLIVE, owlEDU, owlXR), and the logo wordmark is lower-case. Append-only records (the decision log, the
logbook, old changelog entries) keep their wording ([start page](README.md) §5).
