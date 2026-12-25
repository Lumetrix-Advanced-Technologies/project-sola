# Onboarding — Set up your machine

> Status: **Living** · Owner: Platform · Created 2026-12-18 · Last reviewed 2026-12-19 · Goal: from a fresh Linux or
> macOS machine to the whole stack running, verified and tested, in the first two hours of day one · Start page:
> [onboarding](README.md) · Depth: [local-dev runbook](../runbooks/local-dev.md) · Ports and stack:
> [contract](../architecture/00-architecture-contract.md) §3

This page is the ordered path. Each step links to the runbook that owns the detail; when the two disagree, the runbook
wins and this page is fixed in the same change (three known disagreements, where this page is right, are in §11).

> **Checked 2026-12-18** against the `Makefile` (`make help`), the root `package.json` and each workspace's scripts,
> `.env.example`, `docker-compose.yml`, `services/core/go.mod`, `services/core/cmd/owletly` (its usage text), the seed
> (`internal/platform/seed`, `internal/modules/identity/seed.go`), `services/brain/Makefile` and `pyproject.toml`,
> `netlify.toml` and `.github/workflows/ci.yml`. The health answers below were read from a running dev stack. The whole
> path has not yet been replayed on a freshly installed machine: if a step fails, `make help` and
> `go run ./cmd/owletly --help` (from `services/core`) are right, and this page is wrong.

Contents (day one: §1 to §11; first week: §12 to §15): 1 What you will have · 2 Install the tools · 3 Clone and
configure · 4 Start the infrastructure · 5 Migrate and seed · 6 Run owletly-core · 7 Run owletly-brain · 8 Run the web
apps · 9 Sign in · 10 Check the whole stack · 11 Run the tests · 12 The demo site · 13 Every day ·
14 Troubleshooting · 15 Where next

---

## 1. What you will have

Everything runs on your machine. Every outside system (Meta, couriers, bKash, SSLCommerz, Stripe, telephony,
marketplaces) is a deterministic **simulator**, so nothing you do can reach a real provider or move real money
([ADR-0012](../adr/0012-integration-ports-and-simulators.md), D-026). The rules that apply from the first command
(no secrets in Git, simulators only, row-level security, forward-only migrations) are in the
[start page](README.md) §5.

| Part | Code | Port | Started by |
|---|---|---:|---|
| PostgreSQL 17 + pgvector | Docker (`docker-compose.yml`) | 55432 | `make up` |
| Redis (optional in dev) | Docker | 56379 | `make up` |
| NATS JetStream (optional in dev), monitoring | Docker | 54222, 58222 | `make up` |
| `owletly-core`: the Go API and workers | `services/core` | 8080 | `make run` |
| `owletly-brain`: the Python AI service (optional) | `services/brain` | 8090 | `make brain-run` |
| Merchant console | `apps/console` | 5173 | `npm run dev:console` |
| Owletly ops, the operations console | `apps/ops` | 5174 | `npm run dev:ops` |
| Shopper pages: checkout, order status, play, try | `apps/checkout` | 5175 | `npm run dev:checkout` |
| owletly.com: landing, pricing, draft legal pages | `apps/site` | 5176 | `npm run dev:site` |
| The demo site (static, no backend) | `apps/demo` | 8765 | `npm run demo:serve` |

The ports are fixed (D-025) so every document and default agrees. The local-dev runbook budgets about 15 minutes from
a fresh checkout once the tools are installed; the first Go build and `npm ci` download a lot, so a slow connection
takes longer. A laptop with 8 GB of RAM is enough if you start only what you need (§4, §14).

## 2. Install the tools

Install them before day one if you can ([start page](README.md) §1): together they take longer than the plan's first
half hour. You also need at least 10 GB of free disk for the images, `node_modules` and the Go caches.

| Tool | Version | Where the repository pins it | Check |
|---|---|---|---|
| Git, GNU make, curl, jq | any recent | none (the root README's API examples use `jq`) | `make --version` |
| GitHub CLI (`gh`), signed in | any recent | none; [first tasks](first-tasks.md) uses `gh pr list`, `gh pr create`, `gh pr checks` and `gh pr ready` | `gh auth status` names your account |
| Docker with the Compose plugin | Compose v2 or newer: `docker compose`, not the old `docker-compose` | images in `docker-compose.yml`: `pgvector/pgvector:pg17`, `redis:7-alpine`, `nats:2-alpine` | `docker compose version` |
| Go | 1.27 | `services/core/go.mod` (`go 1.27`); CI reads its Go version from that file; `services/core/Dockerfile` (`FROM golang:1.27.5-alpine@sha256:…`, pinned by digest) | `go version` prints `go1.27.x` |
| Node.js with npm | 24 (22 or newer is accepted) | CI (`node-version: 24`), `netlify.toml` (`NODE_VERSION = "24"`), `deploy/prod/web.Dockerfile` (`NODE_VERSION=24`); the root `package.json` `engines` says `>=22`. There is no `.nvmrc` | `node --version` prints `v24.x` |
| Python with `venv` | 3.12 or newer | `services/brain/pyproject.toml` (`requires-python = ">=3.12"`); CI and `services/brain/Dockerfile` use 3.12 | `python3 --version` |

You do not need a local `psql`: `make psql` runs it inside the Postgres container. Use Node 24 like CI: the demo
site's build scripts are TypeScript that Node runs directly, and its runbook names Node 24
([demo](../runbooks/demo.md) §8).

* **Linux:** Docker Engine with the Compose plugin. Let your user run Docker without `sudo`
  (`sudo usermod -aG docker $USER`, then log out and in again). On Debian and Ubuntu, Python's `venv` is a separate
  package (`python3-venv`, or `python3.12-venv` for a side-by-side 3.12).
* **macOS:** Docker Desktop provides `docker compose`. `xcode-select --install` provides Git and make. Use `lsof`
  where this page says `ss` (§14).

```bash
git --version && make --version | head -1 && curl --version | head -1 && jq --version
gh auth status
docker --version && docker compose version
go version          # go1.27.x
node --version      # v24.x
npm --version
python3 --version   # 3.12 or newer
```

## 3. Clone and configure

```bash
git clone <repository URL> owletly   # private: your lead gives you the URL and access (SSH or HTTPS)
cd owletly                    # quote the path in every cd if it contains a space
git switch dev                # the integration branch (runbooks/git-workflow.md); master is production
cp .env.example .env          # development defaults; .env is git-ignored
make help                     # every make target, one line each
```

The repository is due to move to a Lumetrix organisation ([accounts and secrets](../runbooks/accounts-and-secrets.md),
A9), so this page names no URL.

What `.env` does ([local-dev](../runbooks/local-dev.md) §3 has every variable):

* Every value in it is a development default. The secrets are deliberately fake, and `owletly-core` refuses to start
  with them when `OWLETLY_ENV=prod`. Never put a real credential in `.env.example`, the KB or Git.
* The root `Makefile` loads `.env`, so every `make` target uses it. A bare `go run` inside `services/core` does **not**:
  it uses the defaults compiled into the code, which leave NATS, Redis and the brain off. To give a bare command the
  file, load it first: `set -a; . ../../.env; set +a`.
* As copied, `.env` points core at NATS, Redis and the brain (`OWLETLY_NATS_URL`, `OWLETLY_REDIS_URL`,
  `OWLETLY_BRAIN_URL`). **Small machine:** skip the copy (the compiled defaults need only Postgres), or keep the file
  and leave `OWLETLY_NATS_URL=` and `OWLETLY_REDIS_URL=` empty: core then dispatches events in-process and caches in
  memory, with the same semantics (D-040).
* `OWLETLY_LOG_FORMAT=text` is easier to read in a terminal than the default `json`.
* An `ANTHROPIC_API_KEY` for the brain is optional. If you use one, keep it in your own `.env` or shell; never commit
  it. The brain works fully offline without any key.

## 4. Start the infrastructure

```bash
make up        # docker compose up -d --wait: Postgres :55432, Redis :56379, NATS :54222 (monitoring :58222)
make ps        # postgres, redis and nats: "healthy"
```

On a small machine with NATS and Redis switched off (§3), start Postgres alone:

```bash
docker compose up -d --wait postgres
```

The first start of a new volume runs `services/core/deploy/postgres-init/00-extensions.sql`: it creates the
extensions `vector`, `pgcrypto`, `citext` and `pg_trgm` (also in `template1`, so test databases inherit them) and the
runtime role `owletly_app`. Check:

```bash
docker compose exec postgres psql -U owletly -d owletly -c "select extname from pg_extension order by 1"
```

The data lives in the Docker volumes `owletly_owletly_pg` and `owletly_owletly_nats`. `make down` stops the containers
and keeps them. Depth: [local-dev](../runbooks/local-dev.md) §4.

## 5. Migrate and seed

```bash
make migrate          # the platform schema first, then every module in dependency order
make migrate-status   # every migration file and its state: applied, pending, modified or missing
make migrate-verify   # exits 1 when an applied file changed on disk; on a fresh database it passes
make seed             # the demo workspace "Dhaka Threads Ltd.", its staff, the platform operator, the owlEDU starter academy
make modules          # the registered modules and their manifests
```

* The first `make migrate` downloads the Go modules and compiles the CLI: give it a few minutes.
* Both can be run again: `migrate` applies only what is pending, and the seed adds what is missing and never resets
  a password it already set.
* The seed is **development only**: it creates users with a published password. It refuses to run with
  `OWLETLY_ENV=prod` and is never run against staging or production.

Check the demo workspace exists:

```bash
docker compose exec postgres psql -U owletly -d owletly -c "select slug, name from platform.tenants where slug = 'dhaka-threads'"
#      slug      |        name
#  dhaka-threads | Dhaka Threads Ltd.
```

Depth: [local-dev](../runbooks/local-dev.md) §5, [migrations](../runbooks/migrations.md) §2.

## 6. Run owletly-core

Install the web dependencies first (§8, `npm ci`) if you will need them today: never run `npm ci` next to the first Go
build on a small machine. Then use one terminal per server. From the repository root:

```bash
make run       # owletly-core --role=all: the API and the workers (outbox relay, jobs, consumers) on :8080
```

The first `make run` compiles every module for a few minutes; until then the checks below answer "connection
refused". In another terminal:

```bash
curl -s localhost:8080/healthz ; echo
# {"role":"all","service":"owletly-core","status":"ok","version":"dev"}
curl -s localhost:8080/readyz ; echo
# {"status":"ok", ..., "components":{"brain":{...},"nats":{...},"postgres":{...},"redis":{...},"schema":{...}}}
```

| `/readyz` component | Healthy | What else you may see |
|---|---|---|
| `postgres` | `ok` | `down` (critical): Postgres is not running or the URL is wrong |
| `schema` | `ok` | `down` (critical): the database was migrated by a newer build than the one running (§14) |
| `nats`, `redis` | `ok` | `disabled` when the URL is empty, which is fine in dev; `down` (critical) when the URL is set and the service is not answering |
| `brain` | `ok` | `disabled` when `OWLETLY_BRAIN_URL` is empty; `down` makes the whole answer `degraded`, not `down`: core falls back to its in-process heuristic brain |

* A log line `database has pending migrations; run make migrate` means the code is newer than your database:
  `make migrate`, then restart `make run`.
* Keep `--role=all` in dev. `make run-api` and `make run-worker` split the roles; an API without a worker never
  delivers events ([outbox and events](../runbooks/outbox-and-events.md) §1).
* `http://localhost:8080/metrics` serves the Prometheus metrics.

Depth: [local-dev](../runbooks/local-dev.md) §6.

## 7. Run owletly-brain

Optional: without it core uses its in-process heuristic brain (and, while `.env` names `OWLETLY_BRAIN_URL`,
`/readyz` says `degraded`).

```bash
make brain-venv      # once, and again after pyproject.toml changes: services/brain/.venv with the dev tools
make brain-run       # owletly-brain on 127.0.0.1:8090
```

If `python3` is older than 3.12, name a newer one: `make brain-venv PY=python3.12`.

```bash
curl -s localhost:8090/healthz ; echo
# {"status":"ok","service":"owletly-brain","version":"0.1.0"}
curl -s localhost:8090/v1/info | head -c 300 ; echo
# {"service":"owletly-brain", ..., "deterministic_nlu":true,"providers":{"nlu":{"name":"rules", ...
```

`"deterministic_nlu":true` and the `rules` provider mean offline rules and templates: no model and no key needed. In
dev the brain serves its interactive API documentation at `http://127.0.0.1:8090/docs`. Do not install its `e5` extra
on a small machine (real embeddings, it pulls in torch). How the brain picks a model, and the paid API fallbacks:
[AI models](../runbooks/ai-models.md) §1 and §5. Depth: [`services/brain/README.md`](../../services/brain/README.md).

## 8. Run the web apps

```bash
npm ci                    # once, at the repository root: every workspace, exactly as package-lock.json says (what CI runs)
npm run dev:console       # merchant console   http://localhost:5173
npm run dev:ops           # Owletly ops        http://localhost:5174
npm run dev:checkout      # shopper pages      http://localhost:5175
npm run dev:site          # optional: owletly.com on http://localhost:5176
```

* `make web-dev-console`, `make web-dev-ops` and `make web-dev-checkout` run the same scripts. `make web-install` runs
  `npm install`, which may rewrite `package-lock.json`; prefer `npm ci` unless you are changing dependencies.
* Each Vite dev server forwards the API paths (`/v1`, `/public`, `/hooks` and, depending on the app, `/ops` and
  `/mcp`) to `http://localhost:8080`. `OWLETLY_API_URL=http://host:port` points them at another core.
* The dev servers use `--strictPort`: if a port is taken they stop instead of moving to another port (§14).
* Start only the apps you work on, and never run `npm ci` next to a Go build on a small machine.

## 9. Sign in

Development only: the password of every seeded login is **`owletly-dev-password`** (`OWLETLY_SEED_PASSWORD`). It is
deliberately public, it exists only in development databases loaded by `make seed`, and it is never used anywhere
else.

| Login | Role | Sign in at |
|---|---|---|
| `owner@dhakathreads.test` | owner of Dhaka Threads Ltd. | console, `http://localhost:5173` (every product) |
| `accounts@dhakathreads.test` | accountant | console (books) |
| `sales@dhakathreads.test` | sales | console (orders, inbox, contacts) |
| `warehouse@dhakathreads.test` | warehouse | console (stock, purchasing) |
| `ops@owletly.local` | platform operator | Owletly ops, `http://localhost:5174` |

* Outside production, two-step login for operators is optional (`OWLETLY_OPERATOR_MFA` defaults to `optional`), so the
  operator signs in with the password alone in dev.
* Shopper pages need no login: in the console open **Checkout links**, then open a link
  (`http://localhost:5175/o/<token>`).
* The simulators decide by the last digit of a phone number: `0` to `6` for the happy path, `7`, `8` and `9` for
  failures, refusals and risky customers ([simulators](../runbooks/integrations-simulator.md) §3).

The same check through the API:

```bash
login() { curl -s -X POST localhost:8080/public/v1/identity/auth/login -H 'content-type: application/json' \
  -d "{\"email\":\"$1\",\"password\":\"owletly-dev-password\"}" | jq -r .access_token; }

TOKEN=$(login owner@dhakathreads.test)
curl -s localhost:8080/v1/identity/me -H "authorization: Bearer $TOKEN" | head -c 300 ; echo

OPS_TOKEN=$(login ops@owletly.local)
curl -s localhost:8080/ops/v1/system -H "authorization: Bearer $OPS_TOKEN" | grep -o '"integrations_mode":"[a-z]*"'
# "integrations_mode":"simulator"
```

Next, follow one order end to end with the root README's
[payments quickstart](../../README.md#payments-quickstart-simulator-mode) ([start page](README.md) §4, 1:30).

## 10. Check the whole stack

| Part | Check | Healthy |
|---|---|---|
| Containers | `make ps` | `postgres` (and `redis`, `nats` if you started them) `healthy` |
| Schema | `make migrate-status` | nothing `pending`, `modified` or `missing` |
| Demo data | the `platform.tenants` query in §5 | one row, `dhaka-threads` |
| owletly-core | `curl -s localhost:8080/readyz` | `"status":"ok"` (`degraded` only because the brain is off is fine) |
| owletly-brain | `curl -s localhost:8090/healthz` | `"status":"ok"` |
| NATS, if used | `curl -s localhost:58222/healthz` | `{"status":"ok"}` |
| Console | sign in as `owner@dhakathreads.test` | the Dhaka Threads home page with data |
| Owletly ops | sign in as `ops@owletly.local` | the overview; `"integrations_mode":"simulator"` in `/ops/v1/system` |
| Shopper pages | open a checkout link from the console | the shop's checkout page, in the shop's name |

## 11. Run the tests

From the repository root unless the block says otherwise. On day one run the narrow ones (one package, the web
workspace you touched) and leave the full Go suite to CI: the whole CI Go job, `go test -p 2 ./...` included, took
about 10 minutes on GitHub's runner on 2026-12-18, and a laptop is slower, more so on a first, uncached run.

| What | Command | Needs |
|---|---|---|
| Go, unit and integration | `make test` | `make up`: Postgres and NATS (the JetStream test fails without NATS). `make test GOTEST_P=1` on a small machine |
| Go, unit only | `make test-unit` | nothing: the database tests skip |
| Go vet and formatting | `make vet`, then `gofmt -l .` in `services/core` (prints nothing when clean; `make fmt` rewrites) | nothing |
| Brain | `make brain-test` | the brain's venv (ruff, then pytest) |
| Web | `npm run typecheck && npm test && npm run lint` | `npm ci` |
| Web build | `npm run build` | `npm ci`; builds console, ops, checkout and the site |
| End to end | `make e2e`, or one scenario: `make e2e E2E_RUN=TestRefusal` | a running, seeded `owletly-core` (`--role=all`) in simulator mode |

One Go package, with its database tests:

```bash
cd services/core
export OWLETLY_TEST_DATABASE_URL='postgres://owletly:owletly@localhost:55432/postgres?sslmode=disable'
go test -p 2 ./internal/modules/sales/...     # your module's id in place of sales
```

`testkit.NewDB` creates a throw-away database named `owletly_t_<random>` per test package on that server; without the
variable those tests skip. One web workspace: `npm test -w @owletly/console` (or `@owletly/ops`, `@owletly/checkout`,
`@owletly/ui`, `@owletly/sdk`). One brain test file: `cd services/brain && .venv/bin/python -m pytest tests/test_reply.py`.

**Where the local-dev runbook is behind** (reported for the fix phase; until it is fixed, this page is right):
`make up` is `docker compose up -d --wait` (the runbook's §4 leaves out `--wait`); the test URL is an admin URL ending
in `/postgres`, as in `.env.example` and the `Makefile`, not in `/owletly` (§8 there): `testkit` connects there and
creates each test database from `template1`; and leftover test databases are named `owletly_t_*`, not
`owletly_test_%` (§9 there).

About `make e2e` ([e2e runbook](../runbooks/e2e.md) §1, §3, §4):

* It drives the running stack over HTTP the way shoppers, merchants, operators and providers do, and refuses a stack
  that is not in simulator mode.
* Each run adds thirteen `E2E … <run>` workspaces to your dev database. To prune old ones (dev, or a disposable copy,
  only): `cd services/core && go run ./cmd/owletly dev prune-e2e --dry-run`, then run it again without `--dry-run`.

What CI runs, job by job, and the day-one gate before you push: [how we work](how-we-work.md) §4.

## 12. The demo site

The demo is one static site with the site, the console, ops and the checkout answering from a recording made on a
scratch stack. It needs neither Go, Docker nor the backend, only Node and `npm ci`.

```bash
npm run demo:build                 # apps/demo/dist
npx playwright install chromium    # once per machine, for the smoke test
npm run demo:smoke                 # headless checks of the build (it serves the build itself)
npm run demo:serve                 # http://localhost:8765 (service workers need localhost or https)
```

Open `http://localhost:8765/`: `/app/` is the console signed in as the demo owner, `/ops/` is Owletly ops, `/pay/` the
demo payment link. What you change stays in your browser tab. Recording a new demo (`npm run demo:record`) needs the
whole dev stack and Playwright's Chromium and took about 45 minutes when last measured: not a first-day task. Depth:
[demo](../runbooks/demo.md) §3 and §5.

## 13. Every day

| When | Do |
|---|---|
| You pulled new commits | `npm ci` if `package-lock.json` changed; `make migrate`, then restart `make run`; `make brain-venv` reinstalls when `pyproject.toml` changed |
| You stop for the day | Ctrl-C the servers; `make down` stops the containers and keeps the data |
| You want a fresh database | `docker compose down -v`, then `make up`, `make migrate`, `make seed` ([local-dev](../runbooks/local-dev.md) §9). It deletes this project's two volumes only |
| You need binaries | `make build` writes `services/core/bin/owletly-core` (the server) and `services/core/bin/owletly` (the CLI). Run the server binary: the CLI prints its usage and exits, and nothing serves :8080 (BUG-0569) |
| You want to look at the data | `make psql`. It connects as `owletly`, the compose superuser, and superusers bypass RLS, so you see every tenant (forced RLS still applies to an owner that is not a superuser). The application runs as `owletly_app` and sees one tenant's rows: [cheat sheet](cheat-sheet.md) §8 shows how to look as it does |
| You want logs | core and the brain log to their terminals; `make logs` follows the containers |

## 14. Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| `bind: address already in use` from `make up` (55432, 56379, 54222, 58222) or `make run` (8080) | another stack or an old process holds the port | find it (Linux `ss -ltnp \| grep :8080`, macOS `lsof -nP -iTCP:8080 -sTCP:LISTEN`) and stop it. The ports are fixed by D-025; if you must move one, change it only on your machine, in compose and the matching URL |
| Vite stops: `Port 5173 is already in use` | another Vite project uses Vite's default port; the apps use `--strictPort` | stop the other dev server |
| `permission denied` on `/var/run/docker.sock` (Linux) | your user is not in the `docker` group | `sudo usermod -aG docker $USER`, then log out and in |
| `curl localhost:8080/readyz` answers "connection refused" | `make run` is still compiling (first use), or stopped with an error | wait a few minutes and read its terminal |
| `make run` stops with `nats: …` or `redis: …`, `make seed` with `redis: …` | `.env` names NATS or Redis but the container is not running | `make up`, or leave both URLs empty (§3) |
| Log: `database has pending migrations` | you pulled new migrations | `make migrate`, then restart `make run` |
| `/readyz` 503, `schema` `down`: "the database schema is newer than this binary" | the database was migrated by a newer branch, then you switched to an older one | switch back, or rebuild the dev database (§13) |
| `make migrate-verify` fails, or a seeder fails on a missing column | an applied migration file changed on disk; a file applied while it was still being edited never runs again (BUG-0094) | restore the applied text from Git and put the change in a new migration; for your own unmerged file, rebuild the dev database. Never edit `platform.schema_migrations` by hand ([migrations](../runbooks/migrations.md) §7) |
| `extension "vector" is not available` | Postgres without pgvector | use the compose image (`make up`) |
| The dev database is a mess, or a volume from an old checkout | leftovers in `owletly_owletly_pg` | `docker compose down -v`, then §4 and §5. Never `docker volume prune` or `docker system prune --volumes` on a shared Docker host: they delete other projects' volumes |
| Your SQL as `owletly_app` returns zero rows | RLS: no tenant context | the app uses `db.InTenantTx`; in `psql` see [cheat sheet](cheat-sheet.md) §8 and [local-dev](../runbooks/local-dev.md) §10 |
| `too many connections` while testing | many test packages at once | `make test GOTEST_P=1` (the default is 2) |
| `make brain-venv`: `ensurepip is not available` | Debian or Ubuntu without Python's `venv` package | install `python3-venv` (or `python3.12-venv`), then `make -C services/brain clean` and `make brain-venv` |
| `make brain-venv`: `requires a different Python` | `python3` is older than 3.12 | `make -C services/brain clean`, then `make brain-venv PY=python3.12` |
| `npm run demo:smoke`: `Executable doesn't exist` | Playwright's Chromium is not installed (`npm ci` does not download it) | `npx playwright install chromium` from the repository root |
| Chromium cannot start on Linux: `error while loading shared libraries` | system libraries Chromium needs are missing | `npx playwright install-deps chromium` (asks for `sudo`), or `OWLETLY_DEMO_BROWSER=/path/to/chrome` |
| `npm run demo:build` fails on Node | Node older than 24 | use Node 24 ([demo](../runbooks/demo.md) §8) |
| `make e2e`: `login … failed` | the seed is not loaded, or `OWLETLY_SEED_PASSWORD` differs | `make seed`; more causes in [e2e](../runbooks/e2e.md) §4 |
| The machine swaps or freezes | Redis, NATS, the brain, three Vite servers and a Go build at once | start Postgres only (§3, §4), one Vite server, `GOTEST_P=1`, one heavy build at a time; skip the brain's `e5` extra |

More symptoms and fixes: [local-dev](../runbooks/local-dev.md) §10, [e2e](../runbooks/e2e.md) §4,
[demo](../runbooks/demo.md) §8, [simulators](../runbooks/integrations-simulator.md) §9.

## 15. Where next

* The rest of day one: the [onboarding start page](README.md) §4.
* The code, folder by folder and one request end to end: the [codebase tour](codebase-tour.md).
* The reading order for your first week: the [start page](README.md) §6.
* Words you will meet (COD, RTO, Mushak, upazila): [glossary](../product/glossary.md).
* What already went wrong: the [bug log](../logbook/bugs.md) index.
