# Runbook — Local development

> Status: **Living** · Owner: Platform · Created 2026-11-18 · Contract: §2 (layout), §3 (stack and ports)
> Goal: from a fresh checkout to a running Owletly stack with the demo tenant in about 15 minutes, on a laptop with
> 8 GB of RAM or less.

Contents: 1 Prerequisites · 2 Ports · 3 Environment · 4 Start the infrastructure · 5 Migrate and seed ·
6 Run the services · 7 Demo logins · 8 Tests · 9 Reset and clean up · 10 Troubleshooting

> **Verified 2026-12-01.** The commands below were checked against the code and a running stack; these exist: `services/core/cmd/owletly` (`migrate up|status`, `seed`, `modules`,
> `outbox status`, `jobs list`, `version`), `services/core/cmd/owletly-core` (`--role=all|api|worker`), the root `Makefile` targets
> (`make help` lists them: `up`, `down`, `migrate`, `seed`, `run`, `brain-venv`, `brain-run`, `web-install`, `web-dev-console`,
> `web-dev-ops`, `web-dev-checkout`, `test`, `test-unit`) and `.env.example`. The quickstart in the repo-root `README.md` was run
> against a live stack (login returned a token). If a flag spelling differs from this page, `make help` / `owletly --help` win and
> this page is fixed in the same change.

---

## 1. Prerequisites

| Tool | Version | Used for |
|---|---|---|
| Docker + Compose v2 | recent | Postgres (pgvector), Redis, NATS |
| Go | 1.27 | `services/core` |
| Node.js + npm | ≥ 22 | `apps/*`, `packages/*` (npm workspaces at the repo root) |
| Python | 3.12+ | `services/brain` |

Redis and NATS are **optional** in dev (empty `OWLETLY_REDIS_URL` → in-memory cache and rate limits; empty
`OWLETLY_NATS_URL` → in-process event dispatch with the same inbox semantics, D-040). On a small machine start only
Postgres.

## 2. Ports

Fixed so every document and default agrees (D-025). High ports avoid clashes with other local stacks.

| Port | Service | Notes |
|---:|---|---|
| 8080 | owletly-core API | `GET /healthz`, `/readyz`, `/metrics`; `/v1`, `/public/v1`, `/hooks`, `/ops/v1` |
| 8090 | owletly-brain | `GET /healthz`, `GET /v1/info` |
| 5173 | console (Vite) | merchant workspace |
| 5174 | ops (Vite) | operations control plane |
| 5175 | checkout (Vite) | public mobile checkout; `OWLETLY_PUBLIC_BASE_URL` defaults to `http://localhost:5175` |
| 55432 | PostgreSQL 17 + pgvector | user `owletly`, password `owletly`, database `owletly` (dev only) |
| 56379 | Redis | optional |
| 54222 / 58222 | NATS client / monitoring | optional; monitoring `http://localhost:58222` |

## 3. Environment

All variables are prefixed `OWLETLY_` and documented in the repo-root `.env.example`. Defaults compiled into
`internal/platform/config` already match the docker compose stack, so **a plain checkout runs with no environment
set**. The ones you may touch:

| Variable | Default | Meaning |
|---|---|---|
| `OWLETLY_ENV` | `dev` | `dev` \| `test` \| `prod`. `prod` refuses the dev secrets below and `OWLETLY_CORS_ORIGINS=*` |
| `OWLETLY_HTTP_ADDR` | `:8080` | core listen address |
| `OWLETLY_ADMIN_ADDR` | empty | a second listener for `/healthz`, `/readyz` and `/metrics` (which then leave `OWLETLY_HTTP_ADDR`); empty = all on `OWLETLY_HTTP_ADDR` ([deploy](deploy.md) §1.8) |
| `OWLETLY_TRUSTED_PROXIES`, `OWLETLY_CLIENT_IP_HEADER` | loopback and private; `X-Forwarded-For` | which peers' forwarding header names the client, and which header ([deploy](deploy.md) §1.8). A request from `localhost` with `X-Forwarded-For` is taken as that address |
| `OWLETLY_DRAIN_DELAY` | `0s` | on SIGTERM, `/readyz` answers 503 `draining` for this long before the shutdown |
| `OWLETLY_DATABASE_URL` | `postgres://owletly:owletly@localhost:55432/owletly?sslmode=disable` | owner connection; the runtime pool then does `SET ROLE owletly_app` |
| `OWLETLY_TEST_DATABASE_URL` | – | admin URL used by `testkit.NewDB` to create throw-away databases; same server as above |
| `OWLETLY_NATS_URL` | empty | e.g. `nats://localhost:54222`; empty = in-process bus |
| `OWLETLY_REDIS_URL` | empty | e.g. `redis://localhost:56379/0`; empty = in-memory |
| `OWLETLY_BRAIN_URL` | empty | e.g. `http://localhost:8090`; empty = local heuristic brain inside core |
| `OWLETLY_INTEGRATIONS_MODE` | `simulator` | `simulator` \| `live` — keep `simulator` in dev (D-026) |
| `OWLETLY_JWT_SECRET`, `OWLETLY_PII_PEPPER`, `OWLETLY_LINK_SECRET` | `dev-only-insecure-…-0000` | obviously fake; **must** be replaced in prod |
| `OWLETLY_SEED_PASSWORD` | `owletly-dev-password` | password for the demo users (dev only) |
| `OWLETLY_KB_DIR` | `../../kb` | the KB served read-only to ops |
| `OWLETLY_CORS_ORIGINS` | the three Vite origins | |
| `OWLETLY_WORKER_CONCURRENCY` | `8` | job workers per process (1–256) |
| `OWLETLY_LOG_LEVEL`, `OWLETLY_LOG_FORMAT` | `info`, `json` | `text` is friendlier in a terminal |
| `ANTHROPIC_API_KEY` | – | brain only; enables Claude replies. **Never commit it.** |

Never put real credentials in `.env.example`, in the KB or in Git. Copy it to `.env` (git-ignored) if you need overrides.

## 4. Start the infrastructure

```bash
cd "/path/to/your/checkout"            # quote the path if it contains a space
docker compose up -d postgres       # minimum; add "redis nats" if you want them
docker compose ps                   # postgres should become "healthy"
```

`make up` is the same thing for the whole stack (`docker compose up -d`). The first start runs
`services/core/deploy/postgres-init/00-extensions.sql`, which creates `vector`, `pgcrypto`, `citext`, `pg_trgm` in
`template1` (so throw-away test databases inherit them) and in `owletly`, and the `owletly_app` runtime role.

Check: `docker compose exec postgres psql -U owletly -d owletly -c "select extname from pg_extension order by 1"`.

## 5. Migrate and seed

From `services/core`:

```bash
go run ./cmd/owletly migrate up       # platform schema first, then every module in dependency order
go run ./cmd/owletly migrate status   # every migration file and its state
go run ./cmd/owletly migrate verify   # exit 1 when an applied file changed on disk (make migrate-verify)
go run ./cmd/owletly modules          # list registered modules, versions, enablement
go run ./cmd/owletly seed             # demo tenant "Dhaka Threads" + users (DEV ONLY)
```

* `migrate up` is idempotent: running it again applies nothing. It records files in `platform.schema_migrations`
  and reports a *modified* checksum instead of re-running an edited file ([`migrations.md`](migrations.md)). If a
  seeder fails on a missing column, run `migrate verify`: a file applied while it was still being edited never re-runs
  (BUG-0094); export `OWLETLY_MIGRATE_STRICT=1` to make `migrate up` refuse such drift.
* `seed` creates a demo tenant, the five demo users (§7), catalogue, stock, contacts, orders and the per-module demo history, and installs
  owlEDU's starter academy (idempotent; operator edits are never overwritten). It is
  **never** run against staging or production: it creates users with a published password. Databases from before the full rename (D-738)
  lived under the old names and are not migrated: the dev database is now `owletly` (fresh migrate + seed).

## 6. Run the services

Use one terminal per service. From the repo root the equivalents are `make run`, `make brain-venv brain-run` and `make web-dev-console` / `web-dev-ops` / `web-dev-checkout`.

```bash
# 1. owletly-core  (roles: api | worker | all; default for dev is all)
cd services/core && go run ./cmd/owletly-core --role=all

# 2. owletly-brain  (optional; core falls back to the in-process heuristic brain)
cd services/brain && make venv && make run        # http://127.0.0.1:8090

# 3. frontends  (once: npm ci at the repo root; then one dev server per app)
npm ci
npm run dev:console      # http://localhost:5173
npm run dev:ops          # http://localhost:5174
npm run dev:checkout     # http://localhost:5175
```

**Restart the server detached from a built binary** (for example after `migrate up`, so the new code and migrations are live): build **`./cmd/owletly-core`**, the server, not `./cmd/owletly`, which is the CLI: it prints its usage and exits, so nothing would serve :8080 (BUG-0569).

```bash
cd services/core && go build -o ./tmp/owletly-core ./cmd/owletly-core
# stop the old listener on :8080, then start the new one with the same environment (e.g. .env.example) and a log file
nohup ./tmp/owletly-core --role=all >> ../../.owletly-core.log 2>&1 &
curl -s localhost:8080/readyz ; echo      # wait for it: the first start after a migration can take about a minute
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
`export OWLETLY_NATS_URL=nats://localhost:54222` before starting core. Inspect: `http://localhost:58222/jsz?streams=true`.

## 7. Demo logins

Seeded by `owletly seed`. All addresses use reserved, non-routable domains. The password is `OWLETLY_SEED_PASSWORD`
(default **`owletly-dev-password`**) — a dev-only value that is deliberately public. The value keeps the old code name on purpose: the seed
never resets an existing user's password, so changing it would lock people out of a shared dev database (D-717, ADR-0023 §6).

| User | Role | Where | Purpose |
|---|---|---|---|
| `owner@dhakathreads.test` | `owner` of the demo tenant "Dhaka Threads" | console `http://localhost:5173` | full merchant experience: catalogue, orders, chat, risk queue |
| `accounts@dhakathreads.test` | `accountant` | console | books: journals, invoices, reports |
| `sales@dhakathreads.test` | `sales` | console | orders, inbox, contacts |
| `warehouse@dhakathreads.test` | `warehouse` | console | stock, purchasing |
| `ops@owletly.local` | platform admin (`pa=true`) | ops `http://localhost:5174` | modules, settings, flags, kill switches, jobs, outbox, KB |

Integrations run as **simulators** with deterministic behaviour keyed by the last digit of a phone number
([`integrations-simulator.md`](integrations-simulator.md) §3) — use phones ending in `0`–`6` for the happy path and
`7`/`8`/`9` to see failures, refusals and risky customers.

## 8. Tests

```bash
# Go (from services/core). -p 2 limits parallel packages to protect RAM.
export OWLETLY_TEST_DATABASE_URL='postgres://owletly:owletly@localhost:55432/owletly?sslmode=disable'
go vet ./... && gofmt -l . && go test -p 2 ./...

# Python (from services/brain)
make test                       # ruff + pytest

# Frontend (from the repo root)
npm run typecheck && npm test && npm run lint
npm run build                   # all three apps; run when changing shared packages
```

Integration tests use `testkit.NewDB(t, modules...)`, which creates an isolated database per test package on the
server named by `OWLETLY_TEST_DATABASE_URL` (compose sets `max_connections=300` for this). Without the variable those
tests skip. Quality bar: contract §13.

## 9. Reset and clean up

| Goal | Command | Effect |
|---|---|---|
| Stop everything, keep data | `docker compose down` | containers removed, volumes `owletly_owletly_pg`, `owletly_owletly_nats` kept |
| Fresh database | `docker compose down -v` **then** `docker compose up -d` and §5 | **deletes this project's volumes** — only on a machine where you own them |
| Drop leftover test databases | `psql … -c "select datname from pg_database where datname like 'owletly_test_%'"` and drop them | only if a crashed test run left them behind |
| Re-seed | `owletly seed` again | idempotent where possible; otherwise reset the database |

Never run `docker volume prune` or `docker system prune --volumes` on a shared Docker host: you would delete other
projects' volumes. Remove only what this project created (`docker compose down -v` is scoped to the `owletly` project).

## 10. Troubleshooting

| Symptom | Likely cause | Fix |
|---|---|---|
| `bind: address already in use` on 55432 / 8080 / 517x | another stack or an old process | find the owner (`ss -ltnp \| grep :55432`), stop it, or change the host port in compose and in `OWLETLY_DATABASE_URL` |
| Queries return zero rows although data exists | RLS: the tenant context was not set (or you are querying as `owletly_app` without a tenant) | use `db.InTenantTx`; in `psql` run `SELECT set_config('app.tenant_id','<uuid>', false)` or connect as `owletly` (owner/superuser bypasses RLS) |
| `invalid input syntax for type uuid: ""` | a policy written without `nullif(...,'')` (BUG-0017) | use `platform.enable_tenant_rls()` instead of hand-written policies |
| `extension "vector" is not available` | Postgres without pgvector | use the compose image `pgvector/pgvector:pg17` |
| `too many connections` while testing | many test packages in parallel | `go test -p 2`; compose already raises `max_connections` to 300 |
| Core refuses to start: `refusing dev secrets with OWLETLY_ENV=prod` | `OWLETLY_ENV=prod` with dev secrets | intended; set real secrets or use `OWLETLY_ENV=dev` |
| Core refuses to start: `OWLETLY_JWT_SECRET must be at least 32 characters` | custom short secret | use ≥ 32 characters |
| Events never arrive in dev | worker role not running, or `--role=api` only | run `--role=all`; check `GET /ops/v1/outbox` ([`outbox-and-events.md`](outbox-and-events.md)) |
| Brain unreachable | not started or wrong `OWLETLY_BRAIN_URL` | start it, or unset the variable to use the in-process heuristic |
| Frontend cannot call the API (CORS) | origin not in `OWLETLY_CORS_ORIGINS` | add it (never `*` in prod) |
| Out of memory | Redis + NATS + brain + three Vite servers + Go build at once | start only what you need; run one heavy build at a time |
