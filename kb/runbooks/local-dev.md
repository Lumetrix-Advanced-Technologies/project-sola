# Runbook — Local development

> Status: **Living** · Owner: Platform · Created 2026-11-18 · Contract: §2 (layout), §3 (stack and ports)
> Goal: from a fresh checkout to a running Sola stack with the demo tenant in about 15 minutes, on a laptop with
> 8 GB of RAM or less.

Contents: 1 Prerequisites · 2 Ports · 3 Environment · 4 Start the infrastructure · 5 Migrate and seed ·
6 Run the services · 7 Demo logins · 8 Tests · 9 Reset and clean up · 10 Troubleshooting

> **Honesty note.** The Go CLI (`services/core/cmd/sola`, `cmd/sola-core`), the root `Makefile` and `.env.example`
> are owned by Platform and were still being written when this runbook was drafted. Commands below follow the
> contract (§2: `sola migrate | seed | modules | outbox | jobs`; Makefile targets `dev test lint migrate seed up down`).
> Run `sola --help` / `make help` to confirm exact flag spelling, and fix this document in the same PR if they differ.

---

## 1. Prerequisites

| Tool | Version | Used for |
|---|---|---|
| Docker + Compose v2 | recent | Postgres (pgvector), Redis, NATS |
| Go | 1.27 | `services/core` |
| Node.js + npm | ≥ 22 | `apps/*`, `packages/*` (npm workspaces at the repo root) |
| Python | 3.12+ | `services/brain` |

Redis and NATS are **optional** in dev (empty `SOLA_REDIS_URL` → in-memory cache and rate limits; empty
`SOLA_NATS_URL` → in-process event dispatch with the same inbox semantics, D-040). On a small machine start only
Postgres.

## 2. Ports

Fixed so every document and default agrees (D-025). High ports avoid clashes with other local stacks.

| Port | Service | Notes |
|---:|---|---|
| 8080 | sola-core API | `GET /healthz`, `/readyz`, `/metrics`; `/v1`, `/public/v1`, `/hooks`, `/ops/v1` |
| 8090 | sola-brain | `GET /healthz`, `GET /v1/info` |
| 5173 | console (Vite) | merchant workspace |
| 5174 | ops (Vite) | operations control plane |
| 5175 | checkout (Vite) | public mobile checkout; `SOLA_PUBLIC_BASE_URL` defaults to `http://localhost:5175` |
| 55432 | PostgreSQL 17 + pgvector | user `sola`, password `sola`, database `sola` (dev only) |
| 56379 | Redis | optional |
| 54222 / 58222 | NATS client / monitoring | optional; monitoring `http://localhost:58222` |

## 3. Environment

All variables are prefixed `SOLA_` and documented in the repo-root `.env.example`. Defaults compiled into
`internal/platform/config` already match the docker compose stack, so **a plain checkout runs with no environment
set**. The ones you may touch:

| Variable | Default | Meaning |
|---|---|---|
| `SOLA_ENV` | `dev` | `dev` \| `test` \| `prod`. `prod` refuses the dev secrets below and `SOLA_CORS_ORIGINS=*` |
| `SOLA_HTTP_ADDR` | `:8080` | core listen address |
| `SOLA_DATABASE_URL` | `postgres://sola:sola@localhost:55432/sola?sslmode=disable` | owner connection; the runtime pool then does `SET ROLE sola_app` |
| `SOLA_TEST_DATABASE_URL` | – | admin URL used by `testkit.NewDB` to create throw-away databases; same server as above |
| `SOLA_NATS_URL` | empty | e.g. `nats://localhost:54222`; empty = in-process bus |
| `SOLA_REDIS_URL` | empty | e.g. `redis://localhost:56379/0`; empty = in-memory |
| `SOLA_BRAIN_URL` | empty | e.g. `http://localhost:8090`; empty = local heuristic brain inside core |
| `SOLA_INTEGRATIONS_MODE` | `simulator` | `simulator` \| `live` — keep `simulator` in dev (D-026) |
| `SOLA_JWT_SECRET`, `SOLA_PII_PEPPER`, `SOLA_LINK_SECRET` | `dev-only-insecure-…-0000` | obviously fake; **must** be replaced in prod |
| `SOLA_SEED_PASSWORD` | `sola-dev-password` | password for the demo users (dev only) |
| `SOLA_KB_DIR` | `../../kb` | the KB served read-only to ops |
| `SOLA_CORS_ORIGINS` | the three Vite origins | |
| `SOLA_WORKER_CONCURRENCY` | `8` | job workers per process (1–256) |
| `SOLA_LOG_LEVEL`, `SOLA_LOG_FORMAT` | `info`, `json` | `text` is friendlier in a terminal |
| `ANTHROPIC_API_KEY` | – | brain only; enables Claude replies. **Never commit it.** |

Never put real credentials in `.env.example`, in the KB or in Git. Copy it to `.env` (git-ignored) if you need overrides.

## 4. Start the infrastructure

```bash
cd "/path/to/Project SOLA"          # the path contains a space: always quote it
docker compose up -d postgres       # minimum; add "redis nats" if you want them
docker compose ps                   # postgres should become "healthy"
```

`make up` is the same thing for the whole stack (`docker compose up -d`). The first start runs
`services/core/deploy/postgres-init/00-extensions.sql`, which creates `vector`, `pgcrypto`, `citext`, `pg_trgm` in
`template1` (so throw-away test databases inherit them) and in `sola`, and the `sola_app` runtime role.

Check: `docker compose exec postgres psql -U sola -d sola -c "select extname from pg_extension order by 1"`.

## 5. Migrate and seed

From `services/core`:

```bash
go run ./cmd/sola migrate          # platform schema first, then every module in dependency order
go run ./cmd/sola modules          # list registered modules, versions, enablement
go run ./cmd/sola seed             # demo tenant "Dhaka Threads" + users (DEV ONLY)
```

* `migrate` is idempotent: running it again applies nothing. It records files in `platform.schema_migrations`
  and reports a *modified* checksum instead of re-running an edited file ([`migrations.md`](migrations.md)).
* `seed` creates a demo tenant, the two demo users (§7), catalogue, stock, contacts and a few orders. It is
  **never** run against staging or production: it creates users with a published password.

## 6. Run the services

Use one terminal per service (or `make dev` if the Makefile provides it).

```bash
# 1. sola-core  (roles: api | worker | all; default for dev is all)
cd services/core && go run ./cmd/sola-core --role=all

# 2. sola-brain  (optional; core falls back to the in-process heuristic brain)
cd services/brain && make venv && make run        # http://127.0.0.1:8090

# 3. frontends  (once: npm ci at the repo root; then one dev server per app)
npm ci
npm run dev:console      # http://localhost:5173
npm run dev:ops          # http://localhost:5174
npm run dev:checkout     # http://localhost:5175
```

Smoke test:

```bash
curl -s localhost:8080/healthz ; echo
curl -s localhost:8080/readyz  ; echo
curl -s localhost:8090/v1/info | head -c 400 ; echo      # brain, if running
```

Memory tip: `npm ci` installs a large tree — do it once, not in parallel with a Go build. Start only the apps you
are working on. Redis and NATS can stay stopped.

To exercise the event bus with real JetStream: `docker compose up -d nats`, then
`export SOLA_NATS_URL=nats://localhost:54222` before starting core. Inspect: `http://localhost:58222/jsz?streams=true`.

## 7. Demo logins

Seeded by `sola seed`. Both addresses use reserved, non-routable domains. The password is `SOLA_SEED_PASSWORD`
(default **`sola-dev-password`**) — a dev-only value that is deliberately public.

| User | Role | Where | Purpose |
|---|---|---|---|
| `owner@dhakathreads.test` | `owner` of the demo tenant "Dhaka Threads" | console `http://localhost:5173` | full merchant experience: catalogue, orders, chat, risk queue |
| `ops@sola.local` | platform admin (`pa=true`) | ops `http://localhost:5174` | modules, settings, flags, kill switches, jobs, outbox, KB |

Integrations run as **simulators** with deterministic behaviour keyed by the last digit of a phone number
([`integrations-simulator.md`](integrations-simulator.md) §3) — use phones ending in `0`–`6` for the happy path and
`7`/`8`/`9` to see failures, refusals and risky customers.

## 8. Tests

```bash
# Go (from services/core). -p 2 limits parallel packages to protect RAM.
export SOLA_TEST_DATABASE_URL='postgres://sola:sola@localhost:55432/sola?sslmode=disable'
go vet ./... && gofmt -l . && go test -p 2 ./...

# Python (from services/brain)
make test                       # ruff + pytest

# Frontend (from the repo root)
npm run typecheck && npm test && npm run lint
npm run build                   # all three apps; run when changing shared packages
```

Integration tests use `testkit.NewDB(t, modules...)`, which creates an isolated database per test package on the
server named by `SOLA_TEST_DATABASE_URL` (compose sets `max_connections=300` for this). Without the variable those
tests skip. Quality bar: contract §13.

## 9. Reset and clean up

| Goal | Command | Effect |
|---|---|---|
| Stop everything, keep data | `docker compose down` | containers removed, volumes `sola_sola_pg`, `sola_sola_nats` kept |
| Fresh database | `docker compose down -v` **then** `docker compose up -d` and §5 | **deletes this project's volumes** — only on a machine where you own them |
| Drop leftover test databases | `psql … -c "select datname from pg_database where datname like 'sola_test_%'"` and drop them | only if a crashed test run left them behind |
| Re-seed | `sola seed` again | idempotent where possible; otherwise reset the database |

Never run `docker volume prune` or `docker system prune --volumes` on a shared Docker host: you would delete other
projects' volumes. Remove only what this project created (`docker compose down -v` is scoped to the `sola` project).

## 10. Troubleshooting

| Symptom | Likely cause | Fix |
|---|---|---|
| `bind: address already in use` on 55432 / 8080 / 517x | another stack or an old process | find the owner (`ss -ltnp \| grep :55432`), stop it, or change the host port in compose and in `SOLA_DATABASE_URL` |
| Queries return zero rows although data exists | RLS: the tenant context was not set (or you are querying as `sola_app` without a tenant) | use `db.InTenantTx`; in `psql` run `SELECT set_config('app.tenant_id','<uuid>', false)` or connect as `sola` (owner/superuser bypasses RLS) |
| `invalid input syntax for type uuid: ""` | a policy written without `nullif(...,'')` (BUG-0017) | use `platform.enable_tenant_rls()` instead of hand-written policies |
| `extension "vector" is not available` | Postgres without pgvector | use the compose image `pgvector/pgvector:pg17` |
| `too many connections` while testing | many test packages in parallel | `go test -p 2`; compose already raises `max_connections` to 300 |
| Core refuses to start: `refusing dev secrets with SOLA_ENV=prod` | `SOLA_ENV=prod` with dev secrets | intended; set real secrets or use `SOLA_ENV=dev` |
| Core refuses to start: `SOLA_JWT_SECRET must be at least 32 characters` | custom short secret | use ≥ 32 characters |
| Events never arrive in dev | worker role not running, or `--role=api` only | run `--role=all`; check `GET /ops/v1/outbox` ([`outbox-and-events.md`](outbox-and-events.md)) |
| Brain unreachable | not started or wrong `SOLA_BRAIN_URL` | start it, or unset the variable to use the in-process heuristic |
| Frontend cannot call the API (CORS) | origin not in `SOLA_CORS_ORIGINS` | add it (never `*` in prod) |
| Out of memory | Redis + NATS + brain + three Vite servers + Go build at once | start only what you need; run one heavy build at a time |
