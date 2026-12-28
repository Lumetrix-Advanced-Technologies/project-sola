# Owletly: hosting topology audit (front end, back end and modules on separate servers)

> Status: **Audit; fixes in progress** (the done findings are marked **Done** and listed in §8; batches 1, 2 and 5 done, batch 5 without EDGE-6 and MOD-10) · Owner: Architecture · Date 2026-12-28 · Branch `chore/hosting-topology` (cut from `dev`)
> Inputs: four area audits (web, edge, modules, deploy), merged and deduplicated here. Each finding keeps the id its auditor gave it. Where two auditors raised the same issue, both ids are listed.
> Proposed home: `kb/architecture/hosting-topology.md`, with the decisions recorded in a new ADR-0034 "Hosting topology and module groups".

## 1. Introduction

The founders asked two questions:

1. Can the **front end and the back end be hosted on different servers**? That means each web app on its own host or CDN, and the API elsewhere.
2. Can the **back end's modules be hosted on different servers** too?

This audit covers `apps/*`, `packages/sdk`, `services/core` (platform, contracts, modules, the `owletly-core` binary), `services/brain`, `services/telephony-gateway`, `deploy/*` and the KB. No code was changed.

Severity scale:
- **blocker**: the split cannot run.
- **major**: the split works only with manual hacks, or it breaks a feature.
- **minor**: docs, defaults, polish.

### Short answers

**Front end and back end on separate servers: yes, with fixes.** The code is already structured for it, and production already runs the merchant console cross-origin against `api.<domain>`. No blockers were found. There was one live bug: live-stream reconnects failed cross-origin (WEB-1/EDGE-2). It is fixed (§8, batch 1). Three gaps made other hosting choices fragile:
- the API origin is baked in at build time (open: batch 6);
- the console URL is guessed from the checkout host (fixed in batch 2: `OWLETLY_CONSOLE_URL`, `OWLETLY_OPS_URL`);
- the CORS lists are hard-coded in compose (fixed in batch 2: every origin is an env-file setting).

Ops is the deliberate exception. It stays same-origin behind the sign-in gate.

**Modules on separate servers: not today.** Full per-module services are not a sensible near-term goal. The module boundaries are clean, but:
- every process runs all 20 modules;
- nine modules share database transactions by design (ADR-0002);
- the alpha's simulator mode forces a single process;
- the shipped deploy layer assumes one host.

The realistic step is **module groups**: every server links all modules but serves only a chosen subset, and all groups share one Postgres. It costs about 1.5-2 engineer-weeks once the preconditions are in, and should wait for a measured need.

## 2. What already works

### 2.1 Web tier

| What | Evidence |
|---|---|
| Each app reaches the API through one configurable base URL. That covers SSE, blobs, KB files, feedback and uploads. No API host is hard-coded. | `packages/sdk/src/client.ts:178,185`; `apps/console/src/app/owletly.ts:14`; `apps/ops/src/app/owletly.ts:11`; `apps/checkout/src/main.tsx:24`; `packages/sdk/src/modules/live.ts:136`; `apps/ops/src/pages/KbPage.tsx:215` |
| Bearer-only auth. Tokens live in memory or localStorage, fetch defaults to `same-origin`, there is no API session cookie and no refresh flow. | `packages/sdk/src/auth.ts:1-8,100-170`; `client.ts:191,206`; `httpx/middleware.go:337-367` |
| The console already runs cross-origin in production. | `deploy/prod/web.Dockerfile:66`; `deploy/prod/caddy/Caddyfile:125-128,165-184`; `deploy/prod/compose.yml:72-73` |
| The one cookie flow (connect consent binding) is designed for a cross-origin API. It uses SameSite=None when cross-site, takes Secure from the redirect scheme, and falls back to a confirm token. | `client.ts:217-223,268-286`; `connect/consent.go:21-40,64-118`; `middleware.go:270-276` |
| CSP `connect-src` comes from the same variable as the client, and tests pin the meta tag and the header to each other. | `deploy/web/vite.ts:53,63-66`; `apps/console/src/csp.ts:64`; `deploy/web/headers.ts:99,120`; `deploy/web/headers.test.ts` |
| Host-agnostic static configs for `_headers`, nginx, Caddy, Envoy and Vercel. Each has an SPA fallback and returns 404 for a missing asset. | `deploy/web/vite.ts:68-77`; `deploy/web/hosts/console/nginx.conf:34,44`; `deploy/web/validate.sh`; `kb/runbooks/web-hosting.md` §3 |
| The POS service worker never caches the API, and its navigation fallback denies API paths. | `apps/console/vite.config.ts` (VitePWA block); `apps/console/src/pos/lib/sw.ts:43-45` |
| The site and the demo are fully static. | `deploy/web/headers.ts:131-140`; `apps/site/src/pricing/catalog.ts:373-375`; `apps/demo/scripts/build.ts:75-81`; `apps/demo/vercel.json` |

### 2.2 API edge

| What | Evidence |
|---|---|
| CORS is configured per environment. Credentials go only to exact origins. Prod refuses `*`, localhost and non-https credential origins. Preflights are answered before auth. | `config/config.go:89,117,255-264,459-467,597-602`; `httpx/middleware.go:281-330`; `httpx/router.go:69` |
| No absolute URL is built from Host or X-Forwarded-* headers. All links come from config (`APIBaseURL`, `PublicBaseURL`). | `identity/oauth.go:91,220-241`; `notify/service.go:590`; `pilot/decide.go:89`; `payments/settings.go:293-302`; `shield/settings.go:329-339` |
| Request size limits are enforced inside core, not only at Caddy. | `httpx/respond.go:22-23,62,72-85`; `identity/oauth_token.go:55`; `billing/http.go:381` |
| The live SSE stream is safe across replicas behind a load balancer. It polls, sends a 15 s keep-alive and extends its own write deadlines. | `live/stream.go:242-333`; `live/settings.go:37-39`; `httpx/middleware.go:178-198` |
| Payment return and IPN URLs default to the API origin, not to `pay.`. | `payments/settings.go:34-35`; `config.go:727-739` |

### 2.3 Modules and runtime

| What | Evidence |
|---|---|
| No module imports another module. A grep finds no cross-schema SQL. Every cross-schema foreign key targets `platform.*` (194 point at `platform.tenants`). | ADR-0002; migration grep |
| The ports could be turned into network calls without changing their signatures: no `pgx.Tx` in contracts, JSON-tagged DTOs, look-up at call time. | `internal/contracts/*.go`; `internal/platform/ports/ports.go:86-96` |
| Outbox to NATS JetStream with one durable consumer per subscription and inbox dedupe. A consumer can run in any process. | `events/relay.go:330-349,392-440,604-640` |
| The job queue is safe on many servers: SKIP LOCKED, singleton schedules, module-prefixed kinds. | `jobs/jobs.go:21-23,389-397,419-432` |
| The api/worker role split exists, and a schema guard protects rolling deploys. | `cmd/owletly-core/main.go:38-100`; `app/app.go:186-205,252-277,370-380` |
| Caches stay consistent across processes over NATS. Rate limits use shared Redis. | `cachesync/cachesync.go:1-10`; `cache/fallback.go:17-45` |
| Refunds claim a row in their own transaction and then call Payments outside any transaction, so they are already safe over a network. | `sales/payments.go:362-367`; `shield/advance_payments_refunds.go:80-99` |
| Every module mounts under its own URL prefix, so an edge can route by prefix. | `httpx/router.go:83-109`; `Caddyfile:136-159` |
| The brain and the telephony gateway are already separate services with HTTP contracts. | `compose.yml:67-69`; `services/telephony-gateway/README.md`; `integrations/telephony/gateway.go:50-59` |
| Kill switches, module enablement and tenant status live in the shared database and apply on every server. | `module/deps.go:72-95`; `app/deps.go` |

### 2.4 Deploy

| What | Evidence |
|---|---|
| Images are signed and pulled by prefix, so any host can run any image. | `compose.yml:38`; `.github/workflows/release.yml:6,74-76`; `deploy-alpha.yml:12-14` |
| Every dependency of the binary is a URL from the environment. | `compose.yml:55-57,67` |
| No user uploads sit on local disk. Exports are Postgres large objects and the KB is baked into the image. | `identity/export.go:453-466`; `services/core/Dockerfile:42,47` |
| The voice gateway is already set up to run on its own host. | `compose.yml:129-132`; `deploy/voice/compose.voice.yml:76-98` |
| Off-site backups and PITR go to a configurable S3-compatible endpoint. | `compose.yml:26-35,522-524` |

## 3. Findings

Duplicates are merged and every source id is kept.

### 3.1 Blockers

| Ids | Finding | Evidence | Change | Effort |
|---|---|---|---|---|
| MOD-2 | No process can serve only some modules. Every process mounts, schedules and consumes all 20. | `cmd/owletly-core/main.go:55` (`mods := all.Modules()`); `module/registry.go:56-66`; `httpx/router.go:83-109`; `jobs.go:600`; `relay.go:604-640`; `app.go:395-400` | Add `OWLETLY_HOST_MODULES`, keep initialising every module, and filter routes, job kinds, consumers and starters. | M |
| MOD-1 | Nine modules share one database transaction through ambient `db.WithTx` joining: sales, stock, play, checkout, pos, live, shield, connect and books. | `db/db.go:184-196,240-252,307-311,400-411`; `sales/port.go:19-20`; `sales/confirm.go:85-93,210-284`; `checkout/public_submit.go:138,157-160`; `pos/sell.go:222-471`; `live/claims.go:582-631`; `shield/dispatch.go:304-308,566-589`; `connect/settlement.go:205,419,716` | Keep the cluster in one transaction domain, with every module linked everywhere. Remote ports would need sagas, holds or outbox postings (XL). Add a guard test that lists WithTx port calls. | XL (defer) |
| MOD-3 | A binary built with only some modules reports the database as "ahead": /readyz fails and the worker refuses to start. | `app.go:186-213,370-375`; `migrate/migrate.go:477-512` | Avoid it with the MOD-2 design, or skip modules this binary does not embed in `SchemaAhead`. | S |
| MOD-5, DEP-3 | Simulator mode (the alpha) forces one process with role=all. Simulator state is per process, and simulator webhooks go to loopback. | `compose.yml:263-269,285-286`; `integrations/hub.go:85-91,198-210`; `gen-secrets.sh:345-353` | Make `OWLETLY_SELF_URL` configurable and move simulator state to Postgres or Redis, or wait for live graduation. | M |
| DEP-1 | The production compose works on one host only. Every address is a fixed Docker service name, and the data network is internal. | `compose.yml:1,55-57,67,235,777-778`; `Caddyfile:37,44`; `gate/configuration.yml:95`; `compose.sh:69-90` | Make every upstream a variable with today's value as the default, use role compose files selected by `OWLETLY_HOST_ROLES`, and bind data ports to a private interface. | L |
| DEP-2, MOD-12 | No transport security once traffic leaves the Docker network: Postgres `sslmode=disable`, NATS and Redis without TLS, plain HTTP to the brain, an LLM with no key. | `compose.yml:55,57,67,235`; `deploy/prod/nats/nats.conf`; `deploy/ai/compose.ai.yml:45-74` | Use a WireGuard mesh (recommended) or TLS everywhere, and have `--check` refuse plaintext to a non-local host. | L |

### 3.2 Major

| Ids | Finding | Evidence | Change | Effort |
|---|---|---|---|---|
| WEB-1, EDGE-2 | **Done (batch 1, 2026-12-28; §8).** **This bug affected production.** Live-stream reconnects fail the CORS preflight because `Last-Event-ID` is not allowed. The console retries for ever without telling the user. | `httpx/middleware.go:316`; `packages/sdk/src/modules/live.ts:134`; `live/stream.go:345-347`; `live/settings.go:39`; `apps/console/src/modules/live/lib/stream.ts:182-191` | Allow `Last-Event-ID` and add a preflight test. Optionally send `?since=` when cross-origin. | S |
| WEB-4, EDGE-3 | **Done (batch 2, 2026-12-28; §8).** Core has no console or ops URL setting. Both are guessed from the checkout host by label swapping, using three different algorithms. There are up to six per-module overrides, and pilot has none. | `config.go:705-763`; `identity/oauth.go:124-137`; `identity/recovery.go:106-114`; `pilot/stoplink.go:54,118`; `pilot/decide.go:219,358`; `pilot/digest.go:287`; `connect/settings.go:26` | Add `OWLETLY_CONSOLE_URL` and `OWLETLY_OPS_URL`, with derivation as the fallback only. Default the module settings to them. | M |
| WEB-5, EDGE-10, DEP-12 | **Done (batch 2, 2026-12-28; §8).** CORS origins and public URLs are literal labels of one `OWLETLY_DOMAIN` in compose, with no override. | `compose.yml:70-73`; `web-hosting.md:224-225` | Write each as `${VAR:-derived}` and document them. | S |
| WEB-2 | The API URL is baked into the bundle, the meta CSP and `_headers`: one build per API origin. | `apps/*/owletly.ts`; `deploy/web/vite.ts:53,63-66`; `web-hosting.md:221-223` | Add a runtime `/owletly-config.json` and deploy-time CSP substitution (`deploy/web/configure.mjs`). | M |
| WEB-3, EDGE-4, DEP-5 | Ops works same-origin only, because `/ops` returns 404 on `api.`. Yet the reference configs and runbook §3 say to build it against `api.<domain>`. | `Caddyfile:130-146,174-177`; `web.Dockerfile:68`; `deploy/web/hosts.ts:36,61`; `web-hosting.md:136-139` vs `:195` | Declare ops same-origin-only (A-13), render its reference configs with proxy blocks, and fix the runbook. | S |
| DEP-7 | The sign-in gate ties ops, mon and the gated console to the one Caddy host. Its storage is local SQLite. | `Caddyfile:43-48`; `gate/configuration.yml:50-52,90-108`; `compose.yml:126,179-180` | Name an "admin edge" role and document it. Moving the console to a CDN needs a founder decision on the gate. | M |
| EDGE-1, DEP-14 | **Done (batch 5, 2026-12-28; §8).** Client IP has no trusted-proxy setting. Behind a cloud load balancer it can be spoofed (bypassing rate limits and the ops CIDR list). Behind a CDN in front of Caddy, every client collapses to one IP. | `httpx/middleware.go:122-145`; `Caddyfile:36-39`; `security.md:831` | Add `OWLETLY_TRUSTED_PROXIES`, walk XFF from the right, and use Caddy `trusted_proxies` with `{client_ip}`. | M |
| EDGE-5 | **Done (batch 5, 2026-12-28; §8).** `/metrics` and `/readyz` share the public listener. Only a Caddy path rule hides them. | `app/app.go:322-336,345-351`; `Caddyfile:174-177` | Serve them on `OWLETLY_ADMIN_ADDR`. | S |
| EDGE-6, MOD-10 | **Open: left out of batch 5 (2026-12-28, the front-end/back-end split needs only the API behind its own edge; §8).** The worker role has no HTTP listener, so it has no health check and its metrics are never scraped. | `main.go:93-98`; `compose.yml:279-284`; `monitoring/victoriametrics/scrape.yml:8-13` | Start the admin listener in the worker role, and add a healthcheck and a scrape job. | S |
| WEB-6, DEP-6 | The web apps ship inside the Caddy edge image. There are no separate static artefacts, and no API-only edge is possible. | `web.Dockerfile:54-104`; `Caddyfile:118,127,145,162`; `release.yml:74-76,111` | Publish each app's dist and host configs as release assets, and make the Caddyfile app blocks optional. | M |
| MOD-4 | Without NATS, several processes lose events silently, because in-process delivery marks rows as published. Redis and NATS are not required. | `events/relay.go:28-31,352-381`; `config.go:425ff`; `app.go:121-129` | Require NATS and Redis for any multi-process layout. | S |
| MOD-6 | The 15-minute job lease is shorter than 30-minute job timeouts and is never refreshed, so such jobs can run twice. | `jobs.go:64,428,587,621-627,667-680`; `identity/close.go:711,714`; `connect/open_platform.go:153`; `pulse/module.go:114` | Heartbeat `locked_at`, or use a per-kind lease. | S |
| MOD-7 | MCP tool calls and autopilot actions call back into the process's own router. | `app.go:288-305`; `connect/mcp.go:648-670`; `connect/mcp_confirm.go:247-272`; `pilot/execute.go:74-110` | Add `OWLETLY_INTERNAL_API_URL` for targets that are not served locally. | S |
| MOD-8 | The ops dashboard sees only its own process: health, consumers, job kinds. | `ops/overview.go:29-55,133-139,187`; `ops/overview_system.go:86-91` | Add a `platform.processes` heartbeat table that ops aggregates. | M |
| MOD-9 | If identity or ops is left out of a process, auth and the module guard silently fall back to weaker versions. | `app/deps.go:183-207`; `ops/module.go:105-112` | Add a prod startup check on the provider ids. | S |
| DEP-4 | The tooling allows one API container and one worker only. | `gen-secrets.sh:349-353`; `compose.yml:257-277`; `Caddyfile:36-40` | Accept api/N and worker/M, and give Caddy an upstream pool with health checks. | S |
| DEP-8 | Monitoring sees one host. Public probes hit the local Caddy, and the heartbeat URL is hard-coded. | `scrape.yml:10-56,86-104`; `compose.yml:168-177,656,717-728`; `monitoring/heartbeat.sh:26` | Run an agent per host (remote write), add `OWLETLY_EXTERNAL_HOSTS`, and make the heartbeat URL a variable. | L |
| DEP-9 | Backups assume every stateful volume is on one host. | `compose.yml:526-534`; `backup/backup.sh:97-104` | Run per-host restic jobs, or move gate storage to Postgres. | M |
| DEP-10 | The brain and the LLM are wired as containers on core's network. The AI budget is a local file. | `compose.yml:67,346,357`; `compose.ai.yml:73-74,151-154` | Make `OWLETLY_BRAIN_URL` a variable, give the brain a standalone compose with TLS, and move the budget to Redis. | M |

### 3.3 Minor

| Ids | Finding | Evidence | Change | Effort |
|---|---|---|---|---|
| WEB-7 | The console and ops routers ignore `BASE_URL`, so they work only at a host root. | `apps/console/src/app/router.tsx:65`; `apps/ops/src/app/router.tsx:61` | Pass a basename from `BASE_URL`. | S |
| WEB-8 | Cross-app links are guessed from hostname labels. | `apps/console/src/app/alpha.ts:15-16`; `apps/site/prerender/plugin.ts:28`; `play/components/IssueLink.tsx:116`; `developer/pages/Mcp.tsx:28` | Use runtime config keys. | S |
| WEB-9 | Changing an app's origin strands per-origin state, including unsynced POS sales. | `packages/sdk/src/auth.ts`; `apps/console/vite.config.ts`; `apps/checkout/src/lib/networkNotice.ts:34` | Add an origin-change runbook section (drain POS queues first). | S |
| WEB-10 | CORS and CSP failures surface as "check your connection". | `packages/sdk/src/client.ts:232` | Add a distinct cross-origin error and a boot health banner. | S |
| EDGE-7 | **Done (batch 2, 2026-12-28; §8).** Connect `callback_base_url` and `console_url` default to localhost, and closer falls back to the checkout or console origin. | `connect/settings.go:25-26`; `closer/meta_data_deletion.go:155-157`; `closer/meta_connect.go:320-324` | In prod, derive from `APIBaseURL` and `ConsoleBaseURL`. | S |
| EDGE-8 | **Done (batch 2, 2026-12-28; §8).** `OWLETLY_PUBLIC_API_URL` is optional in prod and falls back to the checkout host. | `config.go:449-455,729-739` | Require it in prod. | S |
| EDGE-9 | **Done (batch 1, 2026-12-28; §8).** Preflight cache is short (600 s), and `Vary: Origin` is sent only for allowed origins. | `middleware.go:297-302,317`; `billing/http.go:309,339` | Set Max-Age to 7200, always send Vary, and answer `*` for the public catalog. | S |
| EDGE-11 | **Done (batch 5, 2026-12-28; §8).** Shutdown closes the listener with no draining period. | `app.go:342-372` | Add a draining /readyz state and a delay. | S |
| EDGE-12 | **Done (batch 5, 2026-12-28; §8).** The bind cookie expiry uses `r.TLS` and the request path instead of the original attributes. | `connect/consent.go:131` | Expire it with the original attributes. | S |
| EDGE-13 | **Done (batch 2, 2026-12-28; §8).** The API must sit at the root of its own origin, and this is undocumented. | `httpx/router.go:91-114`; `connect/settings.go:25`; `config.go:449-455` | Reject a path in validation and document the rule. | S |
| EDGE-14, DEP-16, MOD-11 | Docs are stale or overstated: rate limits, the proxy assumption, digest pinning, the ADR-0002 extraction path, who calls Ledger. | `security.md:831-832`; `deploy.md:1023-1031`; `kb/adr/0002-go-modular-monolith.md`; `overview.md:239,716` | Correct them and write ADR-0034. | S |
| MOD-13 | The DB pool size is hard-coded, and LISTEN does not survive transaction-mode PgBouncer. | `app.go:94-97`; `relay.go:560-585`; `overview.md:721` | Add `OWLETLY_DB_MAX_CONNS` and `OWLETLY_DB_DIRECT_URL`. | S |
| MOD-14 | Schemas cannot move to separate databases: foreign keys to `platform.tenants`, shared outbox and jobs tables. | `internal/platform/migrations/0001_platform.sql`; `events/events.go:186-190`; `jobs.go:292` | None now. | L (defer) |
| DEP-11 | One `.env` holds every secret, so every host in a split would carry all of them. | `deploy/prod/.env.example`; `compose.sh:30-35,61,89-90` | Add `gen-secrets.sh --role`. | M |
| DEP-13 | DNS, CAA, smoke and doctor assume one IP and one CA. | `dns.sh:20-21,94-100`; `smoke.sh:18,28`; `doctor.sh:128,140` | Add a per-name target map and a configurable CAA list. | S |
| DEP-15 | Release and deploy run against a single host. | `.github/workflows/deploy-alpha.yml:5-14,57-72`; `deploy.sh:167` | Add `deploy.sh --role` and an ordered matrix. | M |

## 4. Module dependency picture (from `ports.ProvideAs` and `ports.Get`)

- **Kernel, linked everywhere:** identity (Authenticator, Workspace, API keys, sealed secrets) and ops (ModuleChecker, Incidents).
- **Transaction cluster, one transaction domain:** sales, stock, books, play, checkout, pos, live, shield, connect.
- **Separable with small changes:** payments, billing, notify, edu, pulse, try, closer, crm, pilot. These have no ambient-transaction coupling and talk mostly through events. pilot also needs MOD-7.
- **Already separate services:** the brain and the telephony gateway. Across hosts they need TLS or WireGuard (MOD-12).

## 5. Target topology

The topology is sized for a two-person team. Each stage starts only when its trigger is met.

**Stage 0, now: alpha, simulator mode, one VPS.**
- One `owletly-core` process with `--role=all`. MOD-5 forces this.
- Postgres, Redis, NATS and the brain on the same host.
- The Caddy admin edge serves `api.`, `ops.`, `mon.`, `status.` and `auth.`, with the gate.
- The site and the demo go to static hosting.
- The console and checkout stay on the server edge while the console gate is on.
- Work now goes only into correctness and configuration (batches 1-5), so later moves are config changes.

**Stage 1, at live graduation: front end off the box, API and worker split, one database.**
- The console and checkout go to a static host or CDN from release-built artefacts.
- Ops stays on the admin edge permanently. It is same-origin, proxies `/ops/v1` and runs behind forward_auth (A-13).
- `core-api` runs as N replicas and `core-worker` as M replicas. Both use the same full binary.
- NATS and Redis are required.
- The worker gets an admin listener.
- Optionally, a second VPS joins over WireGuard, and the brain or LLM moves to its own host behind TLS and keys.
- Postgres stays single.

**Stage 2, on a measured trigger only: module groups.**
- Every process links all modules. `OWLETLY_HOST_MODULES` selects what each group serves.
- Caddy routes `/v1/<id>`, `/public/v1/<id>` and `/hooks/<id>` to each group.
- Suggested groups:
  - core-commerce: sales, stock, books, crm, checkout, pos, play, shield, live, connect, plus the kernel;
  - core-channels: closer;
  - core-money: payments, billing;
  - core-misc: pulse, try, edu, notify, pilot.
- All groups share one Postgres, each with a connection budget.

**Not planned:** remote ports between modules, a database per module, independent per-module releases. Under ADR-0002 the transaction cluster stays together until a measured need justifies sagas.

**Why this shape:** it delivers what matters (static front ends, horizontal API and worker scaling, isolation of webhook-heavy load) without distributed transactions, a service mesh or extra databases. A team of two can operate that.

## 6. Plan

The plan is in priority order. "Decision" marks anything that changes the architecture or costs money.

| # | Batch | Ids | Effort | Decision |
|---|---|---|---|---|
| 1 | **Done (2026-12-28).** Fix the live-stream CORS bug (production), Max-Age and Vary | WEB-1, EDGE-2, EDGE-9 | S | No |
| 2 | **Done (2026-12-28).** First-class URLs: `OWLETLY_CONSOLE_URL` and `OWLETLY_OPS_URL`, overridable CORS and public URLs in compose, connect and closer defaults, required `PUBLIC_API_URL` without a path | WEB-4, EDGE-3, WEB-5, EDGE-10, DEP-12, EDGE-7, EDGE-8, EDGE-13 | M | No |
| 3 | ADR-0034 and docs: admin edge, ops same-origin, list of transaction-coupled ports, runbook and security fixes, origin-change runbook | WEB-3, EDGE-4, DEP-5, DEP-7, MOD-11, EDGE-14, DEP-16, WEB-9 | S | **Yes:** approve the ADR |
| 4 | Multi-process safety: require NATS and Redis, job lease heartbeat, kernel-port check, DB pool settings | MOD-4, MOD-6, MOD-9, MOD-13 | S | No |
| 5 | **Done (2026-12-28) except EDGE-6, MOD-10 (the worker's listener).** Load-balancer readiness: trusted proxies, admin listener (API and worker), drain on shutdown, cookie attributes | EDGE-1, DEP-14, EDGE-5, EDGE-6, MOD-10, EDGE-11, EDGE-12 | M | No |
| 6 | Front end build-once: runtime config, CSP substitution, release artefacts, optional Caddy app blocks, basename, cross-app links, clear cross-origin errors | WEB-2, WEB-6, DEP-6, WEB-7, WEB-8, WEB-10 | M | No |
| 7 | Move the console and checkout to a static host or CDN: DNS and CAA, external probes | DEP-7, DEP-13, WEB-9, DEP-8 | S-M | **Yes:** gate off for the console, CDN cost |
| 8 | Shared simulator state (lifts the single-process rule) | MOD-5, DEP-3 | M | **Yes:** now, or wait for graduation |
| 9 | Multi-host deploy layer: variable upstreams, role compose files, WireGuard or TLS, replicas, per-host monitoring and backups, per-role secrets, ordered deploys | DEP-1, DEP-2, DEP-4, DEP-8, DEP-9, DEP-10, DEP-11, DEP-15, MOD-12 | L | **Yes:** second server cost, WireGuard or TLS |
| 10 | Module groups: `OWLETLY_HOST_MODULES`, schema-guard fix, internal API URL, process heartbeats | MOD-2, MOD-3, MOD-7, MOD-8 | M-L | **Yes:** architecture change and its trigger |
| 11 | Per-module services: remote ports, sagas, a database per module. Add only the WithTx guard test now. | MOD-1, MOD-14 | XL | **Yes:** defer |

Batches 1-6 need no founder decision. Together they take roughly 2-3 engineer-weeks. They make the front-end split a configuration task and make the backend ready to run as several processes. Batches 7-10 are each started by a founder decision and a measured trigger.

## 7. Method and limits

- The audit was read-only.
- The edge auditor ran `go test ./internal/platform/httpx -run 'CORS|RealIP|ClientIP'`, which passed. Coverage there was thin: one CORS test and none on Allow-Headers (batch 1 added three, §8).
- The modules auditor ran `owletly modules --json`.
- The synthesis re-checked the key evidence lines: `middleware.go:316`, `main.go:55,93-98`, `compose.yml:70-73`, `jobs.go:64`, `live.ts:134` and `web-hosting.md:134-141,195`.
- Not covered: browser-based MCP clients (`/mcp` has no CORS of its own), and load testing of any split.

## 8. Implementation log

### Batch 1 (2026-12-28): live-stream CORS, preflight cache, Vary

- **WEB-1, EDGE-2, done.** `httpx.CORS` (`services/core/internal/platform/httpx/middleware.go`) now allows
  `Authorization, Content-Type, Idempotency-Key, X-Request-ID, Last-Event-ID, MCP-Protocol-Version`
  (`AllowedCORSHeaders`). A fixed allow-list was chosen over reflecting `Access-Control-Request-Headers`: it names
  every non-safelisted header the SDK, the web apps and browser MCP clients send, it is reviewable, and the answer does
  not depend on the request beyond the origin. The SDK (`packages/sdk/src/modules/live.ts`) also sends the cursor as
  `?since=` instead of the header when the API is on another origin (`isCrossOrigin`), so a reconnect preflight asks
  for `Authorization` only; on the same origin it keeps `Last-Event-ID`. The server already read either
  (`live/http.go`). Tests: httpx `TestCORSPreflightAllowsTheStreamCursorAndCachesForTwoHours` (preflights
  `authorization, last-event-id`), SDK `live.test.ts` (header on the same origin, `?since=` across origins).
- **EDGE-9, done.** `Access-Control-Max-Age` is 7200 (`CORSPreflightMaxAge`, Chromium's cap). Once any CORS origin is
  configured, every response carries `Vary: Origin`, whether the origin is allowed, another one or absent; with no
  origin configured nothing changes. Billing's `GET /public/v1/billing/catalog` and `GET /public/v1/billing/quote`
  go through the new `httpx.AnyOrigin`: a simple request (no preflight) from any origin gets
  `Access-Control-Allow-Origin: *` without credentials, and `Origin` is removed from `Vary`, so a shared cache keeps one
  copy that is right for every caller. `AnyOrigin` wraps the GET handler only: a GET that needs a preflight (a header
  outside the Fetch safelist) is answered by `httpx.CORS`, which passes an unlisted origin through to the router, and
  with no OPTIONS route that origin is refused. Today's browser callers send `Accept` only (the SDK's
  `billing.publicCatalog`; the site reads the catalogue at build time, outside a browser), pinned by `billing.test.ts`;
  an OPTIONS answer with `*` can follow if a caller ever needs headers. The auditor's two proposals pull against each other on those routes ("always send Vary" and "the
  cached copy is the same for every origin"); since their answer no longer depends on the origin, dropping `Origin`
  from their `Vary` is the correct header and the one a CDN can cache well. `POST /quote` keeps the platform's CORS
  list. Tests: httpx `TestCORSAlwaysVariesByOriginWhenConfigured`, `TestAnyOriginServesOneCopyToEveryOrigin`,
  `TestAnyOriginAnswersStarWithoutCORSConfigured`, billing `TestPublicCatalogAndQuote` (also the preflight: a listed
  origin passes, another gets no `*`), SDK `billing.test.ts` (the public catalogue request carries `Accept` only). The API-shape snapshot `routes.txt` changed on purpose for the two GET lines (they now
  list the `Access-Control-Allow-Origin: *` and `Access-Control-Expose-Headers` headers).
- Not changed, and not safe behind a cache that ignores `Vary`: the two other `Cache-Control: public, max-age=300`
  answers, identity's `/.well-known/oauth-authorization-server` (`identity/oauth.go`) and connect's
  `/.well-known/oauth-protected-resource[/mcp]` (`connect/oauth_resource.go`). They set `*` only when
  `Access-Control-Allow-Origin` is still empty, so a listed origin keeps `httpx.CORS`'s per-origin answer (with
  `Access-Control-Allow-Credentials` for the console's) and, now, `Vary: Origin`; any other origin gets `*`. Their own
  preflights (identity's `oauthPreflight`, `*` with Max-Age 600; connect's `*` without Max-Age) also stay. Moving them
  onto `httpx.AnyOrigin` is a candidate for a later batch; until then the runbook
  ([web-hosting §3](../runbooks/web-hosting.md)) says to keep them out of such a cache or key it on `Origin`.
- Defaults: no new setting. With `OWLETLY_CORS_ORIGINS` configured (as `deploy/prod/compose.yml` always does), today's
  single-host deployment changes only by the extra `Vary` field, the longer preflight cache and the two billing GETs'
  `*`. With no CORS origin configured at all, `httpx.CORS` still adds nothing, but `GET /public/v1/billing/catalog` and
  `GET /public/v1/billing/quote` now answer `Access-Control-Allow-Origin: *` (and `Access-Control-Expose-Headers`),
  where before they sent no CORS header. That is deliberate: the data is public, read-only, credential-free and rate
  limited per IP, and a CDN-hosted pricing page or checkout must be able to read it from any origin
  (`TestAnyOriginAnswersStarWithoutCORSConfigured`).

### Batch 2 (2026-12-28): every public URL and CORS origin is configuration

- **WEB-4, EDGE-3, done.** `config.Config` has `ConsoleURL` (`OWLETLY_CONSOLE_URL`) and `OpsURL` (`OWLETLY_OPS_URL`).
  `ConsoleBaseURL()` returns the configured console origin, and the new `OpsBaseURL()` the ops one. `DeriveHost` is
  their fallback only, and the three guessing algorithms are now one: `DeriveHost` swaps the first label (pay, api, app
  or ops) and falls back for a local host, an IP address or a host without a dot. Every user goes through them:
  identity's consent redirect (`consoleOrigin` is gone: the oauth `consent_url` setting, else `ConsoleBaseURL`),
  identity's verification, reset, invitation and closure links (notify `console_url`, else `ConsoleBaseURL`), notify's
  `console_url` and `ops_url` (else `ConsoleBaseURL` and `OpsBaseURL`), payments and billing (unchanged code, now on
  the configured origin), connect's `console_url` (below), and pilot's approval, stop, digest and anomaly links, which
  had no override before and now follow `OWLETLY_CONSOLE_URL`. The per-module settings stay as overrides. Validation:
  both are origins with no path (the console is served at a host root, WEB-7); with `OWLETLY_ENV=prod` they are public
  https origins, and `OWLETLY_CONSOLE_URL`, unless it is the API's own origin, must be listed in
  `OWLETLY_CORS_CREDENTIAL_ORIGINS` (otherwise every call from the console fails CORS). Unset in prod, `URLWarnings()`
  names each derived origin, and `owletly-core` logs it at start. Tests: config `TestConsoleAndOpsURLs`,
  `TestDeriveHost`, `TestConsoleBaseURL`; notify `TestConsoleAndOpsURLsFollowTheDeployment`; identity
  `TestLinksFollowTheConsoleURL` (the verification e-mail and the OAuth consent redirect on a configured console). Pilot
  has no new test of its own: its code is unchanged and calls `ConsoleBaseURL()`, which the config tests cover.
- **WEB-5, EDGE-10, DEP-12, done.** `deploy/prod/compose.yml` passes `OWLETLY_PUBLIC_BASE_URL`, `OWLETLY_PUBLIC_API_URL`,
  `OWLETLY_CONSOLE_URL`, `OWLETLY_OPS_URL`, `OWLETLY_CORS_ORIGINS` and `OWLETLY_CORS_CREDENTIAL_ORIGINS` as
  `${VAR:-<derived>}`. One step beyond the proposal: unset, the two CORS lists are built from the three web origins
  rather than from the domain, so moving the console is one `.env` line and its credentialed CORS follows it. An empty
  line is the default. `compose.sh` already drops exported shell variables, so only the env file can override.
  Documented in `deploy/prod/.env.example` §1.1 (commented: the defaults apply), the root `.env.example`,
  [deploy §1.7](../runbooks/deploy.md#17-public-origins-the-api-the-web-apps-and-cors), web-hosting §3.2 and
  alpha.md. Test: deploy `test_compose_public_origins` (defaults, the rehearsal port, each override, the CORS lists
  following the console, the template). **Not done:** the optional suffix pattern for preview deployments
  (`https://*.preview.example.com`). CORS origins stay exact. A wildcard would let any deployment under that suffix call
  the API, and the need is not established. A preview origin can be listed in `OWLETLY_CORS_ORIGINS` by hand.
- **EDGE-7, done.** connect's `settings()` resolves `callback_base_url` and `console_url` left at their development
  defaults (`http://localhost:5173`, `…/apps`) on a production server to `APIBaseURL()` and `ConsoleBaseURL()+"/apps"`,
  the shield `webhookBase` pattern. The console URL is also resolved outside prod when `OWLETLY_CONSOLE_URL` is set.
  Every reader goes through `settings()`: the OAuth redirect, webhook registration, landing links, the Meta app's
  `PublicBaseURL` and WooCommerce verification. A value an operator set still wins. A localhost value left on a
  production server degrades connect's health (`unreachable_urls`, as in payments and billing). In closer, the data
  deletion status URL falls back to `APIBaseURL()` instead of `PublicBaseURL`, and the simulator's TEST consent URL
  falls back to `APIBaseURL()` instead of a relative path. The manual step in deploy §6.4 and the go-live checklist is
  gone. Tests: connect `TestPublicURLsFollowTheDeployment` (also `unreachableURLs`); closer
  `TestDeletionStatusURLFallsBackToTheAPIOrigin`, and `TestMetaConnectFacebookSimulator` now expects the API origin.
- **EDGE-8, done.** With `OWLETLY_ENV=prod`, `OWLETLY_PUBLIC_API_URL` is required. Requiring it was chosen over deriving
  `api.` from the checkout's host: the bundled compose always sets it, and a guess is what this batch removes.
  `APIBaseURL()` keeps its `PublicBaseURL` fallback only for configurations that never ran `Validate`. Test: config
  `TestPublicAPIURLRequiredInProdAndNoPath`.
- **EDGE-13, done.** `OWLETLY_PUBLIC_API_URL` with a path (or a fragment or user info) is refused in every environment.
  A trailing slash is trimmed. The rule ("the API needs its own origin") is stated in
  [overview §7.2](overview.md#72-production-kubernetes-or-vms) and [deploy §1.7](../runbooks/deploy.md#17-public-origins-the-api-the-web-apps-and-cors).
  Same test.
- **Snapshots, changed on purpose.** `testdata/apishape/config.txt`: two new names (`OWLETLY_CONSOLE_URL`,
  `OWLETLY_OPS_URL`), their fields, `OpsBaseURL()` and `URLWarnings()` lines, their probe blocks, the dev probe
  `OWLETLY_PUBLIC_API_URL=https://probe.example:8443/x` (now refused for its path), and the prod blocks (the new
  `OWLETLY_PUBLIC_API_URL is required` error appears in every prod `Validate()` line). `manifests.json`: six setting
  descriptions (closer `meta_public_base_url`, connect `callback_base_url` and `console_url`, identity oauth
  `consent_url`, notify `console_url` and `ops_url`) say where an empty or default value now resolves. No route reads
  or answers anything else (`routes.txt` unchanged).
- **Defaults.** Today's single-host deployment is unchanged. Compose now also passes `OWLETLY_CONSOLE_URL` and
  `OWLETLY_OPS_URL`, with the values the derivation gave (`https://app.<domain>`, `https://ops.<domain>`, plus the
  rehearsal port), and the CORS lists resolve to the same strings as before. connect's two settings at their defaults
  now resolve to `https://api.<domain>` and `https://app.<domain>/apps`, the values deploy §6.4 told operators to set.
  The bundled web image is still built against `api.<OWLETLY_DOMAIN>` (WEB-2, batch 6), so moving the API itself needs
  its own proxy and a web rebuild; deploy §1.7 says so. Outside the bundled compose, a production configuration without
  `OWLETLY_PUBLIC_API_URL` now fails to start. That is the intended EDGE-8 change.
- **Review round (2026-12-28).** A review of the batch found five gaps, all closed:
  - *Settings set by hand win over the new variables.* The old deploy §6.4 and go-live step had operators set connect
    `callback_base_url` and `console_url`, and any module's console setting may be set. An override still wins (that
    is what an override is for), but once `OWLETLY_CONSOLE_URL` or `OWLETLY_OPS_URL` is set, a module's console setting
    on another origin is reported: config `StaleConsoleURL` and `StaleOpsURL`, and `stale_console_urls` in the health of
    notify (`console_url`, `ops_url`; also identity's reset and invitation links), identity (`oauth.consent_url`),
    connect (`console_url`), payments (`connect_return_url`) and billing (`console_billing_url`) degrades it. Without
    the variable nothing is stale (a setting that corrects a guess is the fix). API-side settings are not checked: the
    checkout's host also proxies `/public` and `/hooks`, so another origin there can be right. Deploy §1.7 now lists
    every setting to reset after a move, and §6.4, the checklist and web-hosting say so. Tests: config
    `TestStaleConsoleAndOpsURLs`; `TestStaleConsoleURLs` in notify, connect, payments and billing; identity
    `TestLinksFollowTheConsoleURL` (an override wins and degrades health).
  - *The voice gateway's callback allow-list did not follow the API.* `deploy/voice/compose.voice.yml` now defaults
    `OWLETLY_VOICE_CALLBACK_HOSTS` to `OWLETLY_PUBLIC_API_URL` when it is set, else `api.<domain>`, and the gateway takes
    an origin there and keeps its host (a path, user info or another scheme is refused). Tests: gateway
    `TestConfigFromEnv`; deploy `test_voice_compose_config` (default unchanged, the API moved, an explicit list wins).
  - *The docs promised "https and not local" for every origin.* `OWLETLY_PUBLIC_API_URL` was only checked for https in
    prod; it now also refuses `localhost`, `*.localhost` and loopback addresses, like the others. Test: config
    `TestPublicAPIURLRequiredInProdAndNoPath`.
  - *Removing identity's `consoleOrigin` lost one piece of knowledge.* It fell back to the first credential CORS origin
    when the checkout's host did not start with `pay.`. `ConsoleBaseURL()` now does the same in prod, before the label
    guess, skipping local entries; outside prod the dev default list is not used. `URLWarnings()` says which source the
    guess came from. Test: config `TestConsoleFallsBackToTheCredentialOrigin`.
  - *Case.* Validation compared `OWLETLY_CONSOLE_URL` with the credential list without case, but the CORS middleware
    matched exactly. The middleware now matches origins without case (RFC 6454: scheme and host are case-insensitive;
    browsers send them lower-case) and echoes the browser's own `Origin`. Test: httpx `TestCORSOriginsMatchWithoutCase`.
  - Snapshots: none changed in this round (`config.txt`, `manifests.json`, `routes.txt` and the gateway's
    `apishape.txt` are as batch 2 left them). The credential-origin fallback takes only a public origin with no path,
    so the snapshot's probe values (with a path) still give the label guess.
- **Second review round (2026-12-28).** Stale wording, no change in behaviour:
  - *Two setting descriptions still described the removed guess.* payments `connect_return_url` and billing
    `console_billing_url` said "the console being app.<domain> of OWLETLY_PUBLIC_BASE_URL"; payments `return_base_url`
    and billing `public_api_base_url` said "OWLETLY_PUBLIC_API_URL, else OWLETLY_PUBLIC_BASE_URL", a fallback prod no
    longer has. All four now name `OWLETLY_CONSOLE_URL` or say that `OWLETLY_PUBLIC_API_URL` is required in production.
    `manifests.json` changed on purpose in exactly those four `description` lines (billing `console_billing_url` and
    `public_api_base_url`, payments `connect_return_url` and `return_base_url`); `config.txt`, `routes.txt` and the
    gateway's `apishape.txt` are unchanged. Test: `all` `TestSettingDocsNameTheConfiguredOrigins` (a description that
    names `app.<domain>` or `ops.<domain>` must name `OWLETLY_CONSOLE_URL` or `OWLETLY_OPS_URL`, and none may promise
    the checkout-host fallback for the API origin).
  - *KB lines.* [payments](modules/payments.md) (settings table and the 2026-12-12 entry), the
    [payments runbook](../runbooks/payments.md), [open platform](open-platform.md) (the MCP endpoint in prod and the
    `consent_url` default), [billing](modules/billing.md) (the 2026-12-12 entry), the go-live checklist (step 10b) and
    [pilot](modules/pilot.md) §15 (its links follow `OWLETLY_CONSOLE_URL`; pilot has no setting of its own) now say so.
  - Not changed: `apps/demo/fixtures/ops.json` is a recorded demo walk-through and keeps the descriptions it was
    recorded with; the site's console link (`apps/site/prerender/plugin.ts`) is WEB-8, a later batch.

### Batch 5 (2026-12-28): the API behind its own load balancer or CDN

The third batch done, plan row 5 without the worker's listener (EDGE-6, MOD-10): the founder's goal (2026-12-28, the
web apps apart from the API) needs the API server to sit behind a load balancer or a CDN of its own; the worker's health
and metrics do not change that and stay open. Every new setting defaults to the behaviour before it, so today's
single-host deployment is unchanged.

- **EDGE-1, DEP-14, done.** Core: `httpx.ClientIPConfig` and `httpx.RealIPWith` (`services/core/internal/platform/httpx/clientip.go`)
  replace `RealIP`'s fixed rule, wired from `OWLETLY_TRUSTED_PROXIES` (comma separated CIDRs or addresses, or `none`;
  unset = `httpx.DefaultTrustedProxies`, loopback and RFC 1918 / RFC 4193, exactly the peers trusted before) and
  `OWLETLY_CLIENT_IP_HEADER` (`X-Forwarded-For`, the default, or `X-Real-IP`, `CF-Connecting-IP`, `True-Client-IP`;
  `RouterConfig.ClientIP`, `app.NewHandler`). A forwarding header counts only from a trusted peer. `X-Forwarded-For`
  (every header line) is walked from the right: trusted proxies are skipped, the first other address is the client,
  every hop trusted gives the left-most, and an entry that does not parse ends the walk at the last good hop. Hops
  with a port and IPv4-mapped addresses are understood. One change from the auditor's proposal, and from the old
  rule: by default `X-Real-IP` is **no longer read**. The old rule took `X-Real-IP` first from any private peer, which
  is exactly the spoof of impact (a) when a load balancer passes the client's own header through; now it counts only
  when it is the configured header. The bundled Caddy therefore sends the address it resolved in **both**
  `X-Forwarded-For` and `X-Real-IP` (`header_up … {client_ip}`, replacing what the client sent), so core sees the same
  client either way. Caddy: a `servers` block with `trusted_proxies static {$OWLETLY_EDGE_TRUSTED_PROXIES}` (empty by
  default: Caddy is the edge and trusts nobody, `{client_ip}` = `{remote_host}`), `trusted_proxies_strict` (Caddy
  reads `X-Forwarded-For` from the right too; its default takes the left-most) and `client_ip_headers
  {$OWLETLY_EDGE_CLIENT_IP_HEADER:X-Forwarded-For}` (`CF-Connecting-IP` behind Cloudflare); the edge limits and the
  status page's zones key on `{client_ip}` (this also closes BUG-1233, edge limits keyed on `{remote_host}`).
  `deploy/prod/compose.yml` passes the four variables with empty defaults. DEP-14's second half is documented: the
  edge limits count per Caddy instance, core's Redis-backed limits are the shared ones (Caddyfile, security.md §9,
  deploy.md §1.8). Tests: httpx `TestClientIPBehindProxies` (a spoofed left-most entry behind a load balancer, with the
  default ranges and with a narrowed list; a spoofed private entry; several header lines; `X-Real-IP` ignored unless
  configured; a CDN trusted or not; `CF-Connecting-IP`; `none`; ports, IPv6, IPv4-mapped peers, garbage),
  `TestRouterUsesTheClientIPConfig` (the ops network allow-list cannot be reached with a spoofed left-most entry; the
  router takes the configured header), `TestClientIP`, `TestRequireNetwork`; config `TestTrustedProxiesAndClientIPHeader`;
  app `TestClientIPHeadersAgree`; deploy `test_caddyfile_client_ip` (adapted: no trusted range by default, a CDN's
  ranges and header when set, strict, both headers to core), `test_caddyfile_edge_limits` and `test_status_page_renders`
  (zones keyed on `{http.vars.client_ip}`), `test_compose_load_balancer_settings`. Caddy's behaviour was also checked
  by hand with `caddy:2.11-alpine`: with no trusted range a spoofed `X-Forwarded-For: 1.2.3.4, 5.6.7.8` reaches the
  upstream as the peer's address; with the peer trusted, as `5.6.7.8`.
- **EDGE-5, done.** `OWLETLY_ADMIN_ADDR` (e.g. `:9090`; a listen address, never `OWLETLY_HTTP_ADDR`'s port). When set,
  `App.AdminHandler` serves `/healthz`, `/readyz` and `/metrics` on that listener only, and the public listener keeps
  `/healthz` (an external load balancer's liveness check) and answers 404 for the other two; unset (the default) all
  three stay where they were. The api and all roles start it (`App.ServeHTTP`, which now binds both listeners before
  serving, so a taken port fails at once). Compose passes `${OWLETLY_ADMIN_ADDR:-}` (empty, today's wiring; a port
  only, `:<port>`, which `gen-secrets.sh --check` holds it to) and points the scrape job and the internal probe
  (`OWLETLY_CORE_ADMIN_TARGET` in `scrape.yml`) and the heartbeat (`OWLETLY_HEARTBEAT_READY_URL`) at
  `core-api${OWLETLY_ADMIN_ADDR:-:8080}`, so one `.env` line moves all of them. Not on by default, against the
  auditor's "bind the admin port in compose": in the bundled stack only Caddy reaches `core-api:8080` and `api.`
  already answers 404 for both paths, the rehearsal's E2E suite reads `/readyz` on the published core port, and Docker
  cannot bind a port to one network of a container anyway (the separation is the port). It is the setting to turn on
  when anything else forwards to core (deploy.md §1.8). Tests: app `TestAdminListenerServesTheProbes`,
  `TestWithoutAdminAddrTheProbesStayOnTheListener`, `TestAdminListenerPortInUse`; config `TestAdminAddr`; deploy
  `test_compose_load_balancer_settings` (defaults, the moved target in compose, scrape.yml parses with it),
  `test_heartbeat_checks_the_edge`, `test_gen_check_refuses_bad_values`, `test_metrics_configs_valid`.
- **EDGE-11, done.** `OWLETLY_DRAIN_DELAY` (Go duration, 0..5m, default 0). When `ServeHTTP`'s context ends (SIGTERM),
  the process is marked draining at once: `/readyz` answers 503 `{"status":"draining"}` (`App.Draining`) and kept-alive
  connections close after their current request, while requests are still served; after the delay (a listener failing
  cuts it short) both servers shut down within `OWLETLY_SHUTDOWN_TIMEOUT`, as before. With 0 the shutdown starts at
  once, as before. Compose passes `${OWLETLY_DRAIN_DELAY:-0s}`; with its fixed 25 s shutdown inside a 30 s stop grace
  period, `gen-secrets.sh --check` refuses more than 5 s there (the bundled Caddy does not poll `/readyz`, so only a
  load balancer that forwards to core itself needs it). Tests: app `TestShutdownDrainsBeforeClosing` (503 draining,
  requests and `/healthz` still served, closed only after the delay), `TestShutdownWithoutDrainDelay`; config
  `TestDrainDelay`; deploy `test_compose_load_balancer_settings`, `test_gen_check_refuses_bad_values`.
- **EDGE-12, done.** connect's callback (`public.go`) reads the binding cookie (`takeBindCookie` only reads now) and
  expires it after the state resolved, with `expireBindCookie`: `Path` and `Secure` from the state's redirect URI
  (`bindScope`, shared with `newBindCookie`, so the two can never differ), `SameSite=None` when Secure. When the state
  does not resolve, `CallbackPath` and Secure from `r.TLS`, as before. `Callback` keeps its signature (an internal
  `callback` reports the resolved state). Tests: connect `TestExpireBindCookieKeepsTheSetAttributes` (an https
  callback behind a TLS-terminating load balancer and a rewritten path, a prefixed callback path, http development,
  an unknown state with and without TLS), `TestTakeBindCookieReadsOnly`, and `TestCrossOriginConsentBinding` now checks
  the deletion (`Secure`, `SameSite=None`, the callback path) on a request that came without TLS.
- **Snapshots, changed on purpose.** `testdata/apishape/config.txt` only: four new names (`OWLETLY_ADMIN_ADDR`,
  `OWLETLY_CLIENT_IP_HEADER`, `OWLETLY_DRAIN_DELAY`, `OWLETLY_TRUSTED_PROXIES`), their `<` lookup lines and their
  fields (`TrustedProxies=nil`, `ClientIPHeader=""`, `AdminAddr=""`, `DrainDelay=0s`) in the dev and prod blocks, and
  one probe block per variable and value. No other line changed. `routes.txt` and `handlers.txt` are unchanged: no
  route reads or answers anything new (the callback still reads the one cookie; `/healthz`, `/readyz` and `/metrics`
  are root routes outside the module snapshot).
- **Docs.** [deploy §1.8](../runbooks/deploy.md#18-behind-a-load-balancer-or-a-cdn-client-address-probes-and-draining)
  (new: the six variables, the two topologies, per-edge limits) and §3.2, `deploy/prod/.env.example` §1.2, the root
  `.env.example`, [security](security.md) §9 (the client address) and §3.7 (the cookie's expiry), [overview](overview.md)
  §7.2 and §10, the [architecture contract](00-architecture-contract.md) (variables, HTTP surface),
  [connect](modules/connect.md) §10, [monitoring](../runbooks/monitoring.md) §2 and InternalServiceDown,
  [local development](../runbooks/local-dev.md), ADR-0018 (as built).
- **Not done.** EDGE-6, MOD-10 (the worker role's admin listener, its compose healthcheck and a scrape job for
  core-worker): out of this batch by decision. `core-worker` receives `OWLETLY_ADMIN_ADDR` from the shared environment
  and ignores it (the worker serves no HTTP). The rehearsal's E2E suite (`services/core/e2e`, `rehearse.sh e2e`) reads
  `/readyz` on the published API port, so it needs `OWLETLY_ADMIN_ADDR` unset; the rehearsal's own readiness step
  follows the setting.
