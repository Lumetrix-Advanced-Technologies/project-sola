# Owletly: hosting topology audit (front end, back end and modules on separate servers)

> Status: **Audit; the front-end split done** (the founder, 2026-12-28: "just make the front end and back end separate",
> [ADR-0034](../adr/0034-front-end-and-back-end-hosted-apart.md)). Every finding is marked **Done**, **Partly done** or
> **Out of scope (founder, 2026-12-28)** and the work is logged in §8: batches 1, 2, 5, 6, 3 and 7 done (5 without EDGE-6
> and MOD-10); batches 4 and 8 to 11, the backend's, out of scope · Owner: Architecture · Date 2026-12-28 · Branch
> `chore/hosting-topology` (cut from `dev`)
> Inputs: four area audits (web, edge, modules, deploy), merged and deduplicated here. Each finding keeps the id its auditor gave it. Where two auditors raised the same issue, both ids are listed.
> Home: `kb/architecture/hosting-topology.md`. The decisions are in [ADR-0034](../adr/0034-front-end-and-back-end-hosted-apart.md)
> "The front end and the back end hosted apart" (proposed here as "Hosting topology and module groups"; the founder
> left the module groups out).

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
- the API origin is baked in at build time (fixed in batch 6: a runtime `owletly-config.json`, `deploy/web/configure.mjs` and release artefacts per app);
- the console URL is guessed from the checkout host (fixed in batch 2: `OWLETLY_CONSOLE_URL`, `OWLETLY_OPS_URL`);
- the CORS lists are hard-coded in compose (fixed in batch 2: every origin is an env-file setting).

Ops is the deliberate exception. It stays same-origin behind the sign-in gate.

**Done since (2026-12-28, ADR-0034; §8 batches 3 and 7):** the web apps are a deployment of their own, the web stack
(`deploy/web/stack`), which runs on another server, as a second compose project on the API's host or, for the ungated
apps, on a static host; the API stack runs without any web app; the console's and ops' gate is asked over https from the
web stack; ops stays same-origin on the API's edge by default and can be served by the web stack through a gated
`ops-api.<domain>`. The DNS tools, the doctor, the smoke test and the probes follow where each name is hosted.

**Modules on separate servers: not today.** Full per-module services are not a sensible near-term goal. The module boundaries are clean, but:
- every process runs all 20 modules;
- nine modules share database transactions by design (ADR-0002);
- the alpha's simulator mode forces a single process;
- the shipped deploy layer assumes one host.

The realistic step is **module groups**: every server links all modules but serves only a chosen subset, and all groups share one Postgres. It costs about 1.5-2 engineer-weeks once the preconditions are in, and should wait for a measured need.
The founder left it out on 2026-12-28 (ADR-0034); the backend stays one process group, and the ports that bind it are
listed in [overview §10.3.1](overview.md#1031-transaction-coupled-ports-hosting-topology-mod-1-adr-0034).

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
| MOD-2 | **Out of scope (founder, 2026-12-28: module groups, multi-process and simulator-mode changes, splitting the backend across hosts and per-module services were left out; ADR-0034).** No process can serve only some modules. Every process mounts, schedules and consumes all 20. | `cmd/owletly-core/main.go:55` (`mods := all.Modules()`); `module/registry.go:56-66`; `httpx/router.go:83-109`; `jobs.go:600`; `relay.go:604-640`; `app.go:395-400` | Add `OWLETLY_HOST_MODULES`, keep initialising every module, and filter routes, job kinds, consumers and starters. | M |
| MOD-1 | **Out of scope (founder, 2026-12-28: module groups, multi-process and simulator-mode changes, splitting the backend across hosts and per-module services were left out; ADR-0034).** Its guard test is done (§8, batches 3 and 7: overview §10.3.1 and `TestOverviewListsEveryTransactionCoupledPort`). Nine modules share one database transaction through ambient `db.WithTx` joining: sales, stock, play, checkout, pos, live, shield, connect and books. | `db/db.go:184-196,240-252,307-311,400-411`; `sales/port.go:19-20`; `sales/confirm.go:85-93,210-284`; `checkout/public_submit.go:138,157-160`; `pos/sell.go:222-471`; `live/claims.go:582-631`; `shield/dispatch.go:304-308,566-589`; `connect/settlement.go:205,419,716` | Keep the cluster in one transaction domain, with every module linked everywhere. Remote ports would need sagas, holds or outbox postings (XL). Add a guard test that lists WithTx port calls. | XL (defer) |
| MOD-3 | **Out of scope (founder, 2026-12-28: module groups, multi-process and simulator-mode changes, splitting the backend across hosts and per-module services were left out; ADR-0034).** A binary built with only some modules reports the database as "ahead": /readyz fails and the worker refuses to start. | `app.go:186-213,370-375`; `migrate/migrate.go:477-512` | Avoid it with the MOD-2 design, or skip modules this binary does not embed in `SchemaAhead`. | S |
| MOD-5, DEP-3 | **Out of scope (founder, 2026-12-28: module groups, multi-process and simulator-mode changes, splitting the backend across hosts and per-module services were left out; ADR-0034).** Simulator mode (the alpha) forces one process with role=all. Simulator state is per process, and simulator webhooks go to loopback. | `compose.yml:263-269,285-286`; `integrations/hub.go:85-91,198-210`; `gen-secrets.sh:345-353` | Make `OWLETLY_SELF_URL` configurable and move simulator state to Postgres or Redis, or wait for live graduation. | M |
| DEP-1 | **Out of scope (founder, 2026-12-28: module groups, multi-process and simulator-mode changes, splitting the backend across hosts and per-module services were left out; ADR-0034).** The production compose works on one host only. Every address is a fixed Docker service name, and the data network is internal. | `compose.yml:1,55-57,67,235,777-778`; `Caddyfile:37,44`; `gate/configuration.yml:95`; `compose.sh:69-90` | Make every upstream a variable with today's value as the default, use role compose files selected by `OWLETLY_HOST_ROLES`, and bind data ports to a private interface. | L |
| DEP-2, MOD-12 | **Out of scope (founder, 2026-12-28: module groups, multi-process and simulator-mode changes, splitting the backend across hosts and per-module services were left out; ADR-0034).** No transport security once traffic leaves the Docker network: Postgres `sslmode=disable`, NATS and Redis without TLS, plain HTTP to the brain, an LLM with no key. | `compose.yml:55,57,67,235`; `deploy/prod/nats/nats.conf`; `deploy/ai/compose.ai.yml:45-74` | Use a WireGuard mesh (recommended) or TLS everywhere, and have `--check` refuse plaintext to a non-local host. | L |

### 3.2 Major

| Ids | Finding | Evidence | Change | Effort |
|---|---|---|---|---|
| WEB-1, EDGE-2 | **Done (batch 1, 2026-12-28; §8).** **This bug affected production.** Live-stream reconnects fail the CORS preflight because `Last-Event-ID` is not allowed. The console retries for ever without telling the user. | `httpx/middleware.go:316`; `packages/sdk/src/modules/live.ts:134`; `live/stream.go:345-347`; `live/settings.go:39`; `apps/console/src/modules/live/lib/stream.ts:182-191` | Allow `Last-Event-ID` and add a preflight test. Optionally send `?since=` when cross-origin. | S |
| WEB-4, EDGE-3 | **Done (batch 2, 2026-12-28; §8).** Core has no console or ops URL setting. Both are guessed from the checkout host by label swapping, using three different algorithms. There are up to six per-module overrides, and pilot has none. | `config.go:705-763`; `identity/oauth.go:124-137`; `identity/recovery.go:106-114`; `pilot/stoplink.go:54,118`; `pilot/decide.go:219,358`; `pilot/digest.go:287`; `connect/settings.go:26` | Add `OWLETLY_CONSOLE_URL` and `OWLETLY_OPS_URL`, with derivation as the fallback only. Default the module settings to them. | M |
| WEB-5, EDGE-10, DEP-12 | **Done (batch 2, 2026-12-28; §8).** CORS origins and public URLs are literal labels of one `OWLETLY_DOMAIN` in compose, with no override. | `compose.yml:70-73`; `web-hosting.md:224-225` | Write each as `${VAR:-derived}` and document them. | S |
| WEB-2 | **Done (batch 6, 2026-12-28; §8).** The API URL is baked into the bundle, the meta CSP and `_headers`: one build per API origin. | `apps/*/owletly.ts`; `deploy/web/vite.ts:53,63-66`; `web-hosting.md:221-223` | Add a runtime `/owletly-config.json` and deploy-time CSP substitution (`deploy/web/configure.mjs`). | M |
| WEB-3, EDGE-4, DEP-5 | **Done (batches 3 and 7, 2026-12-28; §8).** Ops works same-origin only, because `/ops` returns 404 on `api.`. Yet the reference configs and runbook §3 say to build it against `api.<domain>`. | `Caddyfile:130-146,174-177`; `web.Dockerfile:68`; `deploy/web/hosts.ts:36,61`; `web-hosting.md:136-139` vs `:195` | Declare ops same-origin-only (A-13), render its reference configs with proxy blocks, and fix the runbook. | S |
| DEP-7 | **Done (batches 3 and 7, 2026-12-28; §8): the admin edge named and kept together, the gate asked over https by the web stack; its storage stays local (one admin edge needs no shared one).** The sign-in gate ties ops, mon and the gated console to the one Caddy host. Its storage is local SQLite. | `Caddyfile:43-48`; `gate/configuration.yml:50-52,90-108`; `compose.yml:126,179-180` | Name an "admin edge" role and document it. Moving the console to a CDN needs a founder decision on the gate. | M |
| EDGE-1, DEP-14 | **Done (batch 5, 2026-12-28; §8).** Client IP has no trusted-proxy setting. Behind a cloud load balancer it can be spoofed (bypassing rate limits and the ops CIDR list). Behind a CDN in front of Caddy, every client collapses to one IP. | `httpx/middleware.go:122-145`; `Caddyfile:36-39`; `security.md:831` | Add `OWLETLY_TRUSTED_PROXIES`, walk XFF from the right, and use Caddy `trusted_proxies` with `{client_ip}`. | M |
| EDGE-5 | **Done (batch 5, 2026-12-28; §8).** `/metrics` and `/readyz` share the public listener. Only a Caddy path rule hides them. | `app/app.go:322-336,345-351`; `Caddyfile:174-177` | Serve them on `OWLETLY_ADMIN_ADDR`. | S |
| EDGE-6, MOD-10 | **Out of scope (founder, 2026-12-28: multi-process changes; left out of batch 5, §8).** The worker role has no HTTP listener, so it has no health check and its metrics are never scraped. | `main.go:93-98`; `compose.yml:279-284`; `monitoring/victoriametrics/scrape.yml:8-13` | Start the admin listener in the worker role, and add a healthcheck and a scrape job. | S |
| WEB-6, DEP-6 | **Done (batch 6, 2026-12-28; §8).** The web apps ship inside the Caddy edge image. There are no separate static artefacts, and no API-only edge is possible. | `web.Dockerfile:54-104`; `Caddyfile:118,127,145,162`; `release.yml:74-76,111` | Publish each app's dist and host configs as release assets, and make the Caddyfile app blocks optional. | M |
| MOD-4 | **Out of scope (founder, 2026-12-28: module groups, multi-process and simulator-mode changes, splitting the backend across hosts and per-module services were left out; ADR-0034).** Without NATS, several processes lose events silently, because in-process delivery marks rows as published. Redis and NATS are not required. | `events/relay.go:28-31,352-381`; `config.go:425ff`; `app.go:121-129` | Require NATS and Redis for any multi-process layout. | S |
| MOD-6 | **Out of scope (founder, 2026-12-28: module groups, multi-process and simulator-mode changes, splitting the backend across hosts and per-module services were left out; ADR-0034).** The 15-minute job lease is shorter than 30-minute job timeouts and is never refreshed, so such jobs can run twice. | `jobs.go:64,428,587,621-627,667-680`; `identity/close.go:711,714`; `connect/open_platform.go:153`; `pulse/module.go:114` | Heartbeat `locked_at`, or use a per-kind lease. | S |
| MOD-7 | **Out of scope (founder, 2026-12-28: module groups, multi-process and simulator-mode changes, splitting the backend across hosts and per-module services were left out; ADR-0034).** MCP tool calls and autopilot actions call back into the process's own router. | `app.go:288-305`; `connect/mcp.go:648-670`; `connect/mcp_confirm.go:247-272`; `pilot/execute.go:74-110` | Add `OWLETLY_INTERNAL_API_URL` for targets that are not served locally. | S |
| MOD-8 | **Out of scope (founder, 2026-12-28: module groups, multi-process and simulator-mode changes, splitting the backend across hosts and per-module services were left out; ADR-0034).** The ops dashboard sees only its own process: health, consumers, job kinds. | `ops/overview.go:29-55,133-139,187`; `ops/overview_system.go:86-91` | Add a `platform.processes` heartbeat table that ops aggregates. | M |
| MOD-9 | **Out of scope (founder, 2026-12-28: module groups, multi-process and simulator-mode changes, splitting the backend across hosts and per-module services were left out; ADR-0034).** If identity or ops is left out of a process, auth and the module guard silently fall back to weaker versions. | `app/deps.go:183-207`; `ops/module.go:105-112` | Add a prod startup check on the provider ids. | S |
| DEP-4 | **Out of scope (founder, 2026-12-28: module groups, multi-process and simulator-mode changes, splitting the backend across hosts and per-module services were left out; ADR-0034).** The tooling allows one API container and one worker only. | `gen-secrets.sh:349-353`; `compose.yml:257-277`; `Caddyfile:36-40` | Accept api/N and worker/M, and give Caddy an upstream pool with health checks. | S |
| DEP-8 | **Partly done (batches 3 and 7, 2026-12-28; §8): the apps hosted elsewhere are probed over the internet (`OWLETLY_PROBE_EXTERNAL_APPS`), the heartbeat's readiness URL is a variable (batch 5); the per-host agents and the worker's metrics are out of scope (the backend's hosts and processes, founder 2026-12-28), and the web server's own metrics and logs are not collected.** Monitoring sees one host. Public probes hit the local Caddy, and the heartbeat URL is hard-coded. | `scrape.yml:10-56,86-104`; `compose.yml:168-177,656,717-728`; `monitoring/heartbeat.sh:26` | Run an agent per host (remote write), add `OWLETLY_EXTERNAL_HOSTS`, and make the heartbeat URL a variable. | L |
| DEP-9 | **Out of scope (founder, 2026-12-28: module groups, multi-process and simulator-mode changes, splitting the backend across hosts and per-module services were left out; ADR-0034).** Backups assume every stateful volume is on one host. | `compose.yml:526-534`; `backup/backup.sh:97-104` | Run per-host restic jobs, or move gate storage to Postgres. | M |
| DEP-10 | **Out of scope (founder, 2026-12-28: module groups, multi-process and simulator-mode changes, splitting the backend across hosts and per-module services were left out; ADR-0034).** The brain and the LLM are wired as containers on core's network. The AI budget is a local file. | `compose.yml:67,346,357`; `compose.ai.yml:73-74,151-154` | Make `OWLETLY_BRAIN_URL` a variable, give the brain a standalone compose with TLS, and move the budget to Redis. | M |

### 3.3 Minor

| Ids | Finding | Evidence | Change | Effort |
|---|---|---|---|---|
| WEB-7 | **Partly done (batch 6, 2026-12-28; §8): the web side works under a path; core's `OWLETLY_CONSOLE_URL` and the rendered host configs still assume a host root.** The console and ops routers ignore `BASE_URL`, so they work only at a host root. | `apps/console/src/app/router.tsx:65`; `apps/ops/src/app/router.tsx:61` | Pass a basename from `BASE_URL`. | S |
| WEB-8 | **Done (batch 6, 2026-12-28; §8).** Cross-app links are guessed from hostname labels. | `apps/console/src/app/alpha.ts:15-16`; `apps/site/prerender/plugin.ts:28`; `play/components/IssueLink.tsx:116`; `developer/pages/Mcp.tsx:28` | Use runtime config keys. | S |
| WEB-9 | **Done (batches 3 and 7, 2026-12-28; §8): web hosting §8.** Changing an app's origin strands per-origin state, including unsynced POS sales. | `packages/sdk/src/auth.ts`; `apps/console/vite.config.ts`; `apps/checkout/src/lib/networkNotice.ts:34` | Add an origin-change runbook section (drain POS queues first). | S |
| WEB-10 | **Done (batch 6, 2026-12-28; §8).** CORS and CSP failures surface as "check your connection". | `packages/sdk/src/client.ts:232` | Add a distinct cross-origin error and a boot health banner. | S |
| EDGE-7 | **Done (batch 2, 2026-12-28; §8).** Connect `callback_base_url` and `console_url` default to localhost, and closer falls back to the checkout or console origin. | `connect/settings.go:25-26`; `closer/meta_data_deletion.go:155-157`; `closer/meta_connect.go:320-324` | In prod, derive from `APIBaseURL` and `ConsoleBaseURL`. | S |
| EDGE-8 | **Done (batch 2, 2026-12-28; §8).** `OWLETLY_PUBLIC_API_URL` is optional in prod and falls back to the checkout host. | `config.go:449-455,729-739` | Require it in prod. | S |
| EDGE-9 | **Done (batch 1, 2026-12-28; §8).** Preflight cache is short (600 s), and `Vary: Origin` is sent only for allowed origins. | `middleware.go:297-302,317`; `billing/http.go:309,339` | Set Max-Age to 7200, always send Vary, and answer `*` for the public catalog. | S |
| EDGE-11 | **Done (batch 5, 2026-12-28; §8).** Shutdown closes the listener with no draining period. | `app.go:342-372` | Add a draining /readyz state and a delay. | S |
| EDGE-12 | **Done (batch 5, 2026-12-28; §8).** The bind cookie expiry uses `r.TLS` and the request path instead of the original attributes. | `connect/consent.go:131` | Expire it with the original attributes. | S |
| EDGE-13 | **Done (batch 2, 2026-12-28; §8).** The API must sit at the root of its own origin, and this is undocumented. | `httpx/router.go:91-114`; `connect/settings.go:25`; `config.go:449-455` | Reject a path in validation and document the rule. | S |
| EDGE-14, DEP-16, MOD-11 | **Done (batches 3 and 7, 2026-12-28; §8).** Docs are stale or overstated: rate limits, the proxy assumption, digest pinning, the ADR-0002 extraction path, who calls Ledger. | `security.md:831-832`; `deploy.md:1023-1031`; `kb/adr/0002-go-modular-monolith.md`; `overview.md:239,716` | Correct them and write ADR-0034. | S |
| MOD-13 | **Out of scope (founder, 2026-12-28: module groups, multi-process and simulator-mode changes, splitting the backend across hosts and per-module services were left out; ADR-0034).** The DB pool size is hard-coded, and LISTEN does not survive transaction-mode PgBouncer. | `app.go:94-97`; `relay.go:560-585`; `overview.md:721` | Add `OWLETLY_DB_MAX_CONNS` and `OWLETLY_DB_DIRECT_URL`. | S |
| MOD-14 | **Out of scope (founder, 2026-12-28: module groups, multi-process and simulator-mode changes, splitting the backend across hosts and per-module services were left out; ADR-0034).** Schemas cannot move to separate databases: foreign keys to `platform.tenants`, shared outbox and jobs tables. | `internal/platform/migrations/0001_platform.sql`; `events/events.go:186-190`; `jobs.go:292` | None now. | L (defer) |
| DEP-11 | **Out of scope (founder, 2026-12-28: module groups, multi-process and simulator-mode changes, splitting the backend across hosts and per-module services were left out; ADR-0034).** One `.env` holds every secret, so every host in a split would carry all of them. | `deploy/prod/.env.example`; `compose.sh:30-35,61,89-90` | Add `gen-secrets.sh --role`. | M |
| DEP-13 | **Done (batches 3 and 7, 2026-12-28; §8).** DNS, CAA, smoke and doctor assume one IP and one CA. | `dns.sh:20-21,94-100`; `smoke.sh:18,28`; `doctor.sh:128,140` | Add a per-name target map and a configurable CAA list. | S |
| DEP-15 | **Out of scope (founder, 2026-12-28: module groups, multi-process and simulator-mode changes, splitting the backend across hosts and per-module services were left out; ADR-0034).** Release and deploy run against a single host. | `.github/workflows/deploy-alpha.yml:5-14,57-72`; `deploy.sh:167` | Add `deploy.sh --role` and an ordered matrix. | M |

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
- The console and checkout go to a static host or CDN from release-built artefacts. **Built 2026-12-28 (ADR-0034):** the
  web stack serves them on another server or as a second project on the same host, gated through `auth.`; a CDN for the
  console still waits for the founders' DEP-7 decision.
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
| 3 | **Done (2026-12-28; §8).** ADR-0034 and docs: admin edge, ops same-origin, list of transaction-coupled ports, runbook and security fixes, origin-change runbook | WEB-3, EDGE-4, DEP-5, DEP-7, MOD-11, EDGE-14, DEP-16, WEB-9 | S | **Yes:** approve the ADR |
| 4 | **Out of scope (founder, 2026-12-28).** Multi-process safety: require NATS and Redis, job lease heartbeat, kernel-port check, DB pool settings | MOD-4, MOD-6, MOD-9, MOD-13 | S | No |
| 5 | **Done (2026-12-28) except EDGE-6, MOD-10 (the worker's listener).** Load-balancer readiness: trusted proxies, admin listener (API and worker), drain on shutdown, cookie attributes | EDGE-1, DEP-14, EDGE-5, EDGE-6, MOD-10, EDGE-11, EDGE-12 | M | No |
| 6 | **Done (2026-12-28; WEB-7 partly, §8).** Front end build-once: runtime config, CSP substitution, release artefacts, optional Caddy app blocks, basename, cross-app links, clear cross-origin errors | WEB-2, WEB-6, DEP-6, WEB-7, WEB-8, WEB-10 | M | No |
| 7 | **Done (2026-12-28; §8), with the web stack as the host; DEP-8 partly.** Move the console and checkout to a static host or CDN: DNS and CAA, external probes | DEP-7, DEP-13, WEB-9, DEP-8 | S-M | **Yes:** gate off for the console, CDN cost |
| 8 | **Out of scope (founder, 2026-12-28).** Shared simulator state (lifts the single-process rule) | MOD-5, DEP-3 | M | **Yes:** now, or wait for graduation |
| 9 | **Out of scope (founder, 2026-12-28).** Multi-host deploy layer: variable upstreams, role compose files, WireGuard or TLS, replicas, per-host monitoring and backups, per-role secrets, ordered deploys | DEP-1, DEP-2, DEP-4, DEP-8, DEP-9, DEP-10, DEP-11, DEP-15, MOD-12 | L | **Yes:** second server cost, WireGuard or TLS |
| 10 | **Out of scope (founder, 2026-12-28).** Module groups: `OWLETLY_HOST_MODULES`, schema-guard fix, internal API URL, process heartbeats | MOD-2, MOD-3, MOD-7, MOD-8 | M-L | **Yes:** architecture change and its trigger |
| 11 | **Out of scope (founder, 2026-12-28); the WithTx guard test is done (§8).** Per-module services: remote ports, sagas, a database per module. Add only the WithTx guard test now. | MOD-1, MOD-14 | XL | **Yes:** defer |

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

### Batch 6 (2026-12-28): the front end built once, shipped separately, hosted anywhere

The fourth batch done, plan row 6 (WEB-2, WEB-6, DEP-6, WEB-7, WEB-8, WEB-10), for the founder's goal of the same day
(the web apps apart from the API). Every new setting defaults to the behaviour before it: the bundled owletly-web image
builds and serves the same four apps on the same names, and nothing in core changed.

- **WEB-2, done.** *Runtime configuration.* Every build of the console, ops and checkout writes
  `dist/owletly-config.json` (`{apiUrl, consoleUrl, siteUrl, checkoutUrl}`; `deploy/web/vite.ts` `runtimeConfigOf`, from
  the build's `VITE_OWLETLY_API_URL` and the new `VITE_OWLETLY_CONSOLE_URL`, `VITE_OWLETLY_SITE_URL`,
  `VITE_OWLETLY_CHECKOUT_URL`; not the site, which has no script). Each app awaits `loadRuntimeConfig`
  (`packages/sdk/src/runtime.ts`; `src/app/runtime.ts` in the console and ops, `src/main.tsx` in the checkout) before it
  creates its client: a production build fetches `${BASE_URL}owletly-config.json` same-origin, `cache: no-store`, with a
  3 s timeout; per key the file wins, else the build's value, else `''`; an invalid value is ignored and named (the API's
  must be an origin, EDGE-13). A host without the file (a 404, a single-page fallback's HTML) means the build's values.
  One step beyond the proposal: when the file cannot be fetched at all, the last file this browser read (localStorage)
  applies, so a till starting offline (the POS app) never falls back to another API than the one it synced with. Dev,
  tests and the demo read the build's values only. *Policy.* `deploy/web/configure.mjs <dist> [--api-url …]
  [--console-url …] [--site-url …] [--checkout-url …] [--hosts DIR] [--check]` (plain Node, no dependencies, with
  `configure.d.mts`) rewrites the file and moves the API origin in every `connect-src`: the meta tag in `index.html`
  (entities as Vite writes them), `dist/_headers`, and under `--hosts` the `OWLETLY_EDGE_OUT` configs (nginx, Caddy,
  Envoy, `site.caddy`, `_headers`). **Against the proposal, no placeholder token:** the build keeps writing its real
  origin, and `configure.mjs` takes the file's old `apiUrl` out and puts the new one right after `'self'` unless the
  directive already allows it (`'self'` for `''`, `https:` for an https origin: the checkout). A placeholder would have
  left every unconfigured build (the bundled image, a Vercel build, `vite preview`) with a policy that names no API, so
  it would call nothing until a host step ran; this way an unconfigured build is exactly today's, and a configured one
  is exactly what a build against the new origin writes. For that the checkout's plain-http API origin moved to right
  after `'self'` like every other app's (`checkoutDirectives`; no reference config changed: they use an https API).
  Also beyond the proposal: the console's `sw.js` precaches `index.html` under its MD5, so `configure.mjs` updates that
  revision (and refuses a precache entry it cannot read), otherwise tills would keep the old policy. `--check` writes
  nothing and exits 1 if a file would change; it is idempotent. A `VITE_OWLETLY_API_URL` with a path now stops the build
  (`apiOriginOf`), since the client joins request paths to it. *Drift check kept on the configured output:*
  `deploy/web/configure.test.ts` checks, for every app and every pair of five origins, that configuring a build for A to B
  gives B's meta policy, `_headers`, `index.html` tag and host configs, and runs real `vite build`s of the console, ops
  and checkout against A and B: the configured A equals B in `owletly-config.json` and `_headers` byte for byte, in the
  meta tag exactly, and the console's precache revision is the configured `index.html`'s hash; plus the file the builds
  write, the URL rule shared with the SDK (`configUrl` = `runtimeUrl` on a list), idempotence, `--check`, errors and the
  command line. SDK: `runtime.test.ts`.
- **WEB-6, DEP-6, done.** *Release artefacts.* (How they are made changed in the second review follow-up below: they
  are now copied out of the owletly-web image.) `deploy/web/release.sh <out> --domain --version` built each app once,
  as `web.Dockerfile` does (the console against `https://api.<domain>`, ops and checkout same-origin, the site,
  `OWLETLY_WEB_META` as the image, the three app URLs of the domain), and packs `owletly-web-<app>-<version>.tar.gz`
  with `<app>/dist/`, `<app>/hosts/` (that build's `OWLETLY_EDGE_OUT` configs) and `<app>/configure.mjs` (not the
  site's), reproducibly (sorted, fixed owner and time), plus `SHA256SUMS`. `.github/workflows/release.yml` has a new job
  `web` that runs it on a tag, signs each archive keylessly (`cosign sign-blob --bundle <archive>.sigstore.json`) and
  attaches archives, bundles and checksums to the GitHub release of the tag. The proposal's other option (a separate
  image per app the edge mounts or pulls) was not taken: the archives serve a static host, a CDN and an edge of its own
  alike, and the combined image stays for the single host. *Optional app blocks.* The Caddyfile's four app hosts sit in
  `(edge_<app>_on)` snippets with an empty `(edge_<app>_off)`, imported as `edge_<app>_{$OWLETLY_EDGE_<APP>:on}`.
  **Per-app variables instead of the proposed `OWLETLY_EDGE_APPS=site,console,ops,checkout`:** neither Caddy's
  `{$VAR}` nor compose can split a list, and translating one in an entrypoint script would not reach a `caddy reload`
  run through `docker exec` (it reads the container's environment), so a reload could silently serve apps that were off;
  four on/off variables keep the `OWLETLY_GATE_CONSOLE` trick, where a typo (or an empty value) names a missing snippet
  and stops the edge. `OWLETLY_EDGE_SITE` (the apex and `www.`), `_CONSOLE`, `_OPS`, `_CHECKOUT`, default `on`, passed by
  compose as `${VAR:-on}`; an app that is off is never read, so an image without it adapts. All four off is an API-only
  edge (`web.Dockerfile` adapts it at build time), ops alone the admin edge. `gen-secrets.sh --check` refuses a value
  other than on or off, and `OWLETLY_EDGE_CONSOLE=off` while `OWLETLY_GATE_CONSOLE` is not off: the gate covers only what
  the edge serves, and opening the alpha's console is DEP-7's founder decision. Tests: deploy
  `test_caddyfile_optional_apps` (the full edge by default and with every value on; the API-only edge without any app
  body; the admin edge with ops still gated; the console alone moved; three bad values refused; compose and the
  template), `test_web_release_artefacts` (release.sh with a fake npm: each build's variables, the archives' contents,
  checksums, reproducible bytes, refused arguments, the workflow's run, sign and upload lines), additions to
  `test_gen_check_refuses_bad_values`, and `test_caddyfile_valid` reads the apex one tab deeper; web `edge.test.ts`
  (the snippets and their imports) and the site's scope-list test (`render.test.ts`, host blocks inside snippets);
  `test_workflows_lint` and `test_shellcheck` cover the new job and script. Checked by hand: a real `release.sh` run for
  `owletly.test` (four archives in 6 s), its console archive configured for another API and its host configs passing
  `deploy/web/validate.sh`; served by `caddy:2.11-alpine` with its `site.caddy`, the console loaded the runtime file,
  linked its legal page to `https://owletly.test`, showed the unreachable-API banner, and logged no CSP violation.
- **WEB-7, partly done.** Both routers take `basenameOf(import.meta.env.BASE_URL)` (`src/app/basename.ts`: the base without
  its trailing slash, none at the root or for a relative base) and are created in `main.tsx` by `createRouter()` after
  the demo hook, so the demo's recorded API answers before a route loads. The demo's `rebase()` and
  `apps/demo/src/runtime/router.ts` are gone; its hooks no longer take or return a router. The console's service worker
  rules follow the base through vite-plugin-pwa's `integration.configureOptions` (`navigationRules(base)` in
  `src/pos/precache.ts`): at the root they are exactly the old ones; under `/app/` the offline fallback answers
  `/app/pos` and denies the API paths under the base and at the root. The proposal named the denylist only; the
  allowlist had to follow too (a root-anchored `/pos` never matches under a base, so a till under a path would not start
  offline), while the root API paths are outside such a worker's scope anyway. The rendered host configs still assume a
  host root (`try_files … /index.html`); web-hosting §3.3 says so. Tests: `basename.test.ts` (console, ops),
  `precache.test.ts` (rules at the root, under four bases, literal matching). What keeps WEB-7 open: core's
  `OWLETLY_CONSOLE_URL` refuses a path (batch 2), so core's links into a console under a path (resets, invitations,
  approvals) cannot name the prefix, and the host configs are rendered for a host root only (see *Not done*).
- **WEB-8, done.** `siteOrigin()` (`apps/console/src/app/alpha.ts`) is the runtime `siteUrl`, else
  `https://owletly.com`, never the `app.` label guess; `testerAgreementUrl`, `termsUrl` and `privacyUrl` follow. The
  site's *Tester sign-in* link is `VITE_OWLETLY_CONSOLE_URL` (`siteOptions`, `SiteOptions.consoleUrl`; invalid stops the
  build), else `https://app.<OWLETLY_EDGE_DOMAIN>` as before: the site has no script, so its key is read at build time.
  The play dialog's game link (`gameLinkUrl`, `play/lib/link.ts`) keeps an absolute link, joins a relative one to the
  runtime `checkoutUrl`, and without one says the link is incomplete instead of prefixing the console's origin. `web.Dockerfile`
  passes the three URLs of its domain (with `OWLETLY_ORIGIN_PORT`), so the rehearsal's legal and sign-in links now keep
  the port the old guess dropped. Not changed: the MCP page (`developer/lib/mcp.ts` `mcpUrl`): it uses the server's
  absolute `endpoint` (from `OWLETLY_PUBLIC_API_URL`, since 2026-12-05) first, and its fallback joins the client's base
  URL, now the runtime `apiUrl`; a base of `''` means the API is reached on this page's origin, which is then the right
  answer. Tests: `LoginPage.test.tsx` (configured, empty, the test build's default), `link.test.ts`, site
  `plugin.test.ts` and `render.test.ts`.
- **WEB-10, done.** A fetch that rejects with the API on another origin while `navigator.onLine` is not false is
  `api_unreachable_cross_origin` (`client.ts` `unreachable`, `API_UNREACHABLE_CROSS_ORIGIN`): still status 0 and
  `isNetwork` (the POS queue and retries behave as before), titled *Server not reachable* (since the review below), its detail
  naming the API's host, with `api_origin` and a CORS / CSP `hint` in the problem; offline or same-origin it stays
  `network_error`. The words never name the vendor (D-587). `ProblemError.network` takes the code and the extra fields.
  The error trail (`createErrorTrail`) records such a failure with that code. `problemNotice` (`packages/ui`) shows the
  SDK's sentence for it, so no module's "check the connection" hides it. At start the console runs `checkApiReachable`
  (a plain uncredentialed GET of `/healthz`, any status reachable; skipped same-origin or offline) and on failure shows
  *The API at <host> is not reachable from this site* above the app, recorded in the trail and dismissible
  (`shell/ApiReachability.tsx`). Ops (same-origin, A-13) and the checkout (shoppers) have no banner. Tests: SDK
  `client.test.ts` (the code, origin, hint and wording; offline and same-origin; `checkApiReachable`) and
  `notify.test.ts`; ui `problem.test.tsx`; console `ApiReachability.test.tsx`. One existing assertion changed on
  purpose: the credentialed-retry test's real outage is cross-origin, so it now expects the new code.
- **Review follow-up (same day).** A review of the batch found six problems; each is fixed or narrowed here.
  - *An API-only or admin edge failed its deploy.* `deploy/prod/smoke.sh`, run by `deploy.sh` after every deploy,
    pointed every app host at the local Caddy and expected the site, the checkout and the app and ops gates there; with
    an `OWLETLY_EDGE_<APP>=off` that host has no site on this edge, so curl answered 000 and the deploy stopped. The
    smoke test now reads `OWLETLY_EDGE_SITE`, `_CONSOLE`, `_OPS` and `_CHECKOUT` from the env file (unset or anything but
    `off` = on, as compose passes them) and lists an app that is off as `skip`, never asking its host; the API, the
    gate, monitoring, MTA-STS and the status page are still checked. Found on the way: `header()` failed under
    `set -e` when an answer had no such header (a host that does not connect), so the smoke test stopped without a FAIL
    line; it now returns ''. Test: `test_smoke_skips_apps_off_the_edge` (a fake curl: the full edge asks every host; an
    app on, by default or written, that does not answer still fails; the API-only edge skips all four and asks none of
    them; the admin edge still checks ops behind the gate).
  - *A configured build could fall back to the API it was built for.* When the runtime file fetch failed or took longer
    than 3 s on a first visit, the build's `VITE_OWLETLY_API_URL` applied, which is still in the bundle but no longer in
    a configured page's policy, so every call failed. Every build of the console, ops and checkout now also writes
    `<meta name="owletly-api-origin" content="<origin>">` into `index.html` next to the policy (`deploy/web/vite.ts`),
    `configure.mjs` moves it with the policy (and refuses an `index.html` without it), and `loadRuntimeConfig` takes the
    API from the page first (`page: pageApiOrigin()`, `PAGE_API_META`), before the file, the stored file and the build.
    The page's API is the one its policy allows, however the fetch fails; rewriting the literal in the hashed bundles
    instead was not taken (it would change files served as immutable under the same name, and their precache entries).
    The other three keys keep their order (file, stored file, build). *The till with an older page:* a service worker's
    precached `index.html` from before the API moved keeps its old policy, so the file's new API would be refused. The
    page's API now wins there too, and a file fetched now that names another API sets `stale` (a stored file never
    does: it may be older than the page); the console shows *A newer version of this page is available* with Reload
    (on a till the start-up then lets the waiting worker take over, `pos/lib/sw.ts`) and records
    `page_older_than_config` in the error trail. Tests: SDK `runtime.test.ts` (the page wins over a failed and a slow
    fetch, the file and the build; `stale` only from a file fetched now; an invalid page value named; `pageApiOrigin`),
    `configure.test.ts` (the tag moves for every app and origin pair; real builds: the configured page names B exactly
    as a build for B, the rest of `index.html` is A's; an old `index.html` refused; the tag name shared with the SDK),
    console `ApiReachability.test.tsx`.
  - *The cross-origin wording overstated the cause.* `navigator.onLine` is also true on a Wi-Fi without internet,
    behind a captive portal or while core restarts during a deploy, and the bundled console is cross-origin, so
    *The connection looks fine* was wrong in today's default deployment. The detail is now *Could not reach the server
    at <host>. Check your connection; if it works, this site may not be allowed to call that server.*, the title *Server
    not reachable*, and the banner asks to check the connection first. The code, `api_origin` and `hint` are unchanged.
  - *Ops read the build's API URL directly.* The data-deletion status link (`apps/ops/src/pages/connect/MetaTab.tsx`)
    joined `VITE_OWLETLY_API_URL`; it now uses the client's base URL (the runtime `apiUrl`). A new guard in
    `configure.test.ts` fails if any console, ops or checkout source but the runtime loaders reads a
    `VITE_OWLETLY_*_URL`; `connectMeta.test.tsx` expects the client's base.
  - *WEB-7 was only partly done.* Under a base the console's service worker cached hashed assets only at `/assets/`
    (the runtime-caching rule was root-anchored) and the web manifest named root-absolute icons, start URL, scope and
    shortcut. The rule is now `isBuildAsset` (`src/pos/precache.ts`: same-origin and under `<base>assets/`, the base
    read from the worker's own URL, since vite-plugin-pwa writes the function into `sw.js` as text), and every URL in
    `public/site.webmanifest` is relative to the manifest (identical at the root). Tests: `precache.test.ts` (the
    function and its serialised copy at the root and under `/app/`), `manifest.test.ts`. WEB-7 is marked partly done in
    §3.3 for core's `OWLETLY_CONSOLE_URL` and the root-only host configs.
  - *The release's web job ran project code with write tokens.* `npm ci` and four builds ran in the job that held
    `contents: write` and `id-token: write`. `release.yml` now has `web-build` (`contents: read`, checkout without
    persisted credentials, `npm ci`, `release.sh`, the archives uploaded as a workflow artifact) and `web` (needs
    `web-build`: downloads the artifact, `sha256sum --check --strict SHA256SUMS`, signs, uploads; no checkout, no npm,
    no project script). `test_web_release_artefacts` checks both jobs' permissions and steps.
- **Second review follow-up (same day).** A second review confirmed the tests and the single-host defaults and found
  six more problems; each is fixed here.
  - *(major) An app off the edge paged forever and showed as down.* The blackbox job `probe-public` probed the apex,
    `app.`, `ops.` and `pay.` straight at Caddy through its monitoring-network aliases whatever `OWLETLY_EDGE_<APP>`
    said, so an app that is off (no site, no certificate here) made `PublicEndpointDown` (critical) fire for good and
    the public status page list it as down while its CDN served it; `doctor.sh` failed its certificate and `dns.sh`
    wrote an A record pointing it here. Now: each app's target in `scrape.yml` carries the switch in a `__edge` label
    and the first relabel rule drops `off` (the label goes with relabelling, so the series and the status page keep
    today's labels); compose passes the four switches to VictoriaMetrics as `${VAR:-on}`. Caddy's monitoring-network
    aliases for the four app names are `${OWLETLY_CADDY_ALIAS_<APP>:-<name>}`, which `compose.sh` exports for every app
    (the real name, or `<app>.edge-off.invalid` when it is off), so core, the worker and the probes on that network
    resolve an app hosted elsewhere through public DNS, and a value in `.env` cannot redirect them (the shell wins over
    the env file). `doctor.sh` lists an app that is off as `skip` instead of asking this Caddy for its certificate;
    `dns.sh` writes no A record for it (table, zone file and Spaceship JSON; the table and zone say *Not listed* and
    that a CA other than Let's Encrypt needs a CAA record), and `--check` skips it. Not taken: probing such an app
    from here through public DNS. The watch VPS has the outside view (ADR-0026 §2), and a rehearsal's `.test` names do
    not resolve publicly, so the probe would page forever there. Tests: `test_probes_follow_the_edge_switches`
    (VictoriaMetrics itself lists the `probe-public` targets: today's six with today's labels when every app is on,
    four with the site and checkout off, two on an API-only edge; the compose aliases both ways; an alias in `.env`
    ignored) and `test_dns_and_doctor_follow_the_edge_switches` (the full edge's names; the site and console off: no
    record in the three formats, the notes, `--check` passes without them; `doctor.sh` with a fake openssl asks for
    exactly the served names).
  - *The release archives were a second build.* `release.sh` rebuilt the apps on the runner's floating Node 24 with
    `VITE_OWLETLY_BUILD` set, while the image built on its pinned `node:24.23.0-alpine` without it (its console reported
    build `dev`), so the image and the archives could differ. `release.sh <out> --image <ref>` now copies
    `/srv/owletly/<app>` and `/etc/caddy/apps/<app>` out of a stopped container of the owletly-web image (nothing in it
    runs) and packs them as before, with this checkout's `configure.mjs`; the release's `images` job uploads the digest
    it pushed (`web-image.ref`) and `web-build` (needs `images`; `contents: read`, `packages: read`, no Node, no npm)
    pulls exactly that digest and packs it. The image now builds with `VITE_OWLETLY_BUILD=${VERSION}`, so its feedback
    reports name the release too.
  - *`release.sh` dropped the image's NEW-15 guard.* The image records its Meta policy in the label
    `org.owletly.web-meta`; `release.sh` refuses an image without it and, when it says `off`, a console whose
    `index.html` or host configs still admit facebook origins (naming the file), as the image build does. Test:
    `test_web_release_artefacts` (a fake docker whose images are directories: the archives hold the image's bytes and
    this checkout's `configure.mjs`; reproducible; `--version`; nothing run or built; Meta off with facebook refused,
    Meta on packed, no label refused; the workflow's digest hand-over, permissions and steps).
  - *The file's `apiUrl` decided nothing, and the console blamed the page.* Since the page's tag wins, an operator who
    edited `owletly-config.json` by hand got no API change and, before, a *newer version* banner whose Reload could
    never help. The loader now re-reads the host's `index.html` past the service worker (`pageUrl`, with the query
    `owletly-page-check=1` that no precache entry matches, `no-store`) when the file names another API than the page:
    if the host's page names the file's API, this page is an older copy (`stale`, the Reload banner as before); if it
    names another, the host's file and page disagree (`configMismatch`): the console shows *This site is not set up
    correctly* without a Reload button and records `page_config_mismatch`, and every app logs the fix to the browser
    console. When the host's page cannot be read, a page a service worker served (`servedByWorker`) counts as stale,
    any other as a mismatch. Web-hosting §3.3 now says plainly that the API is changed with `configure.mjs` only. Tests:
    `runtime.test.ts` (each case, the re-read's URL and cache mode, no re-read when the file agrees or the start is
    offline, `pageApiOriginIn`), `ApiReachability.test.tsx`.
  - *Ops could be switched off but not hosted elsewhere.* Its API (`/ops/v1`) is routed only through `ops.<domain>` on
    this edge and `api.` refuses it. `OWLETLY_EDGE_OPS=off` now means no ops console on this server at all:
    `gen-secrets.sh --check` accepts it with a warning (admins then use the CLI), `smoke.sh` says so instead of
    *served elsewhere*, and `.env.example` §1.3, deploy §1.9 and `release.sh` say the ops archive serves only an edge
    of the API's own server. The admin edge (site, console and checkout off) is the API server's edge of a split
    deployment. Test: `test_gen_check_refuses_bad_values` (the warning, and none by default).
  - *`configure.mjs` took the old origin from the file.* It now takes the origin to remove from the page's own
    `owletly-api-origin` tag (`pageApiOf`), falling back to the file only for a dist without `index.html`, so a
    hand-edited file never leaves the page's old API in a policy; and `configure.mjs <dist>` with no flag applies such
    an edit (the page, its policies and the host configs follow the file). It also refuses an `index.html` without the
    tag before writing anything (it used to write the file first). Test: `configure.test.ts`.
- **Snapshots.** The API-shape snapshots are unchanged (no route reads or answers anything new; core did not change).
  `packages/sdk/api-surface.txt` changed on purpose, by these lines only: the constants `API_UNREACHABLE_CROSS_ORIGIN`,
  `PAGE_API_META`, `RUNTIME_CONFIG_FILE`, `RUNTIME_CONFIG_KEYS`, the types `ApiReachability`,
  `LoadedRuntimeConfig` (with `stale` and `configMismatch`), `LoadRuntimeConfigOptions` (with `page`, `pageUrl` and
  `servedByWorker`), `RuntimeConfig`,
  `RuntimeConfigSource`, the functions `checkApiReachable`, `loadRuntimeConfig`, `pageApiOrigin`, `parseRuntimeConfig`,
  `runtimeUrl`, and `ProblemError.network`'s new code and parameter.
  `packages/ui/api-surface.txt` is unchanged. The reference host configs and `apps/site/vercel.json`
  are unchanged.
- **Docs.** [web hosting](../runbooks/web-hosting.md) §2, §3 (step 1, Vercel), the new §3.3 (the runtime file, its keys
  and fallbacks, `configure.mjs`, the release artefacts and how to verify them, path hosting, the unreachable-API error
  and banner) and §6; [deploy](../runbooks/deploy.md) §1.7 (hosting a web app or the API elsewhere without a rebuild),
  the new §1.9 (`OWLETLY_EDGE_<APP>`, the API-only and admin edges, the console and the checkout off the edge), §2 and
  §8; `deploy/prod/.env.example` §1.1 and the new §1.3; the root `.env.example` (the web build variables);
  [security](security.md) §2.1.1 (`connect-src`); [demo](../runbooks/demo.md) §2.3.
- **Defaults.** The bundled single host is unchanged: the image builds the same apps for the same names, the Caddyfile
  serves all four app hosts unless a variable says off, and compose passes `on`. What a browser sees differently: each
  app fetches its `owletly-config.json` once at start (same origin, about 200 bytes); the console's legal links come
  from the configured site URL (`https://<domain>`, which is what the label guess gave for `app.<domain>`); a failed
  cross-origin call reads differently, and the console checks `/healthz` once when its API is cross-origin (the
  production console's is: one extra request per start, which owletly-core answers with CORS for the listed origins).
- **Not done.** Of the six findings, WEB-7's core side (below). Left as stated in web-hosting §3.3: host configs
  rendered for a path (the SPA fallback under a base is written by hand), and a prebuilt Vercel deploy of an archive (Vercel reads neither
  `_headers` nor the generated configs; its `vercel.json` stays the header source, §3.2). One follow-up for a console
  under a path: core's `OWLETLY_CONSOLE_URL` still refuses a path (batch 2), so its links into such a console (resets,
  invitations, approvals) cannot name the prefix yet; the web side works, the core side is a later change to config
  validation and its snapshot.

### Batches 3 and 7 (2026-12-28): the front end and the back end hosted apart

The founder's decision of 2026-12-28 ("just make the front end and back end separate", [ADR-0034](../adr/0034-front-end-and-back-end-hosted-apart.md),
accepted) narrowed the audit to its first question. These two plan rows (3: the ADR and the docs; 7: moving the console
and the checkout off the API's edge) were built together with the separation itself: the web apps as a deployment of
their own. Module groups, multi-process and simulator-mode changes, splitting the backend across hosts and per-module
services were left out (§3: *Out of scope (founder, 2026-12-28)*). Every new setting defaults to today's behaviour.

- **The separation.** *The web stack* (`deploy/web/stack/`: `compose.yml` with `compose.remote.yml` or
  `compose.local.yml`, `Caddyfile`, `web.sh`, `stage.sh`, `activate.mjs`, `.env.example`) serves the console, the
  checkout and the site, and ops when asked, as the owletly-web image's own files: `stage` copies them into a new
  release of its volume, `configure` (the image build's pinned Node, no network) runs `configure.mjs` on them for the API
  and checks them with `--check`, then makes the release current in one rename, and `edge` (the same image's Caddy)
  serves it read-only with each app's generated headers; `web.sh` reloads Caddy so the header policy follows the page's.
  `web.sh deploy <tag>` writes the version, pulls, verifies the image's signature as `deploy.sh` does, starts it and
  smoke-tests it; `web.sh check` names every bad setting before anything runs. *The API stack* runs without any web app
  (`OWLETLY_EDGE_<APP>=off`, batch 6) and its edge serves `api.`, `auth.`, `mon.`, `status.`, the hooks and the mail
  names. *Both on one host* as two compose projects: `OWLETLY_EDGE_<APP>=web` keeps a host on the API's edge (TLS, the
  gate, the API routes, so the checkout and ops stay same-origin) and forwards the rest to the web stack's edge over a
  shared network (`compose.web.yml`, added by `compose.sh` only then; `OWLETLY_WEB_UPSTREAM`); `compose.sh web …` runs
  the web stack's local layout with the API stack's env file and `deploy.sh` brings it up with each release.
  `rehearse.sh split [on|off]` rehearses it. The default (combined) edge is unchanged. Deploy §1.10 has the steps for the
  web stack on another server; web hosting §3.4 describes it for the front end.
- **The gate across servers (point 3; DEP-7).** The web stack's edge asks the API server's gate with `forward_auth` over
  https (`auth.<domain>/api/authz/forward-auth`), with the visitor's cookie (set on the parent domain, so it reaches
  `app.<domain>` on any server) and the visitor's host, scheme, path and method in `X-Forwarded-*`. On the API's edge,
  `OWLETLY_GATE_REMOTE=on` passes `X-Forwarded-Host` and `-Proto` on the authz path to the gate as they came: Caddy's
  default would replace them with `auth.`'s own, and the gate lets everyone open `auth.`, so every visitor would pass
  (found while building: the web edge's own default overwrote the host too, so the passthrough sits on the API side,
  where only the web edge's request reaches the authz path; anyone could already ask that path about `auth.` itself,
  and the answer tells a caller only whether its own cookie may open a host). The gated console must be
  `app.<OWLETLY_DOMAIN>` (`web.sh check`); the web edge fails closed. `gen-secrets.sh --check` now allows the gated
  console off the API's edge only with the remote gate on. *Admin edge*: named in deploy §1.9, §1.10 and overview §7.3 as
  the one machine with Caddy, the gate, ops, mon and the status page. The proposed move of the gate's storage to Postgres
  and its Redis host to a variable was **not done**: it is needed only for a second admin edge, and the web stack asks the
  one gate instead of running its own (ADR-0034, option rejected: a second gate). A static host or a CDN cannot ask the
  gate: the founders' decision on core's access list alone (alpha §5) still stands before the console goes there.
- **Ops (point 4; WEB-3, EDGE-4, DEP-5).** Both options of the audit: (a) the reference host configs are rendered
  same-origin (`hosts.ts` `REFERENCE_API` per app: the console and the checkout against `https://api.owletly.com`, ops
  `''`; `OPS_API_PROXY` adds `/ops/`, `/v1/`, `/public/` to an upstream in nginx, Caddy and Envoy, only in the standalone
  configs, never in `site.caddy`, which an importing edge routes itself), web hosting §3 step 1 excludes ops and step 3
  says what its host must do; (b) the web stack may serve ops (`OWLETLY_WEB_OPS=on`): it gates `ops.` through the same
  gate and forwards the three paths to a new optional `ops-api.<domain>` site on the API's edge (`OWLETLY_EDGE_OPS_API`,
  off by default, gated, 404 outside the three paths; the gate's rule lists it), so ops stays same-origin in the browser
  and needs no credentialed CORS (against the audit's "add it to OWLETLY_CORS_ORIGINS": the default list already holds
  `OWLETLY_OPS_URL`, and same-origin calls need nothing more). The default stays (a)'s: ops on the API's edge (A-13).
  `--check` warns about `OWLETLY_EDGE_OPS=off` only without `ops-api.`, and requires the remote gate with it. Checkout on
  a CDN: its reference config names the API's origin (it did) and the smoke tests now check the API's preflight from its
  origin.
- **DEP-13, done.** One target map, `OWLETLY_DNS_<NAME>` (`server`, `A:<ipv4>[,<ipv6>]`, `CNAME:<target>`, `external`;
  NAME `APEX`, `WWW`, `APP`, `OPS`, `PAY`, `API`, `AUTH`, `MON`, `STATUS`, `OPS_API`) in `deploy/prod/targets.sh`, read by
  `dns.sh` (A, AAAA, CNAME, an ALIAS at the apex; table, zone file, Spaceship JSON; `--check` reads CNAMEs and the apex's
  flattened answer), `doctor.sh` (each certificate where its name points: this server, the other server's address, the
  CDN's name) and `smoke.sh` (each app where it is: the page, the API its runtime file names, the gate). Unset, a web app
  off the edge is `external` and everything is as batch 6 left it. `OWLETLY_CAA_ISSUERS` (default `letsencrypt.org`)
  widens the CAA record. Deploy §1.5.
- **DEP-8, partly done.** `OWLETLY_PROBE_EXTERNAL_APPS=on` (off by default) keeps the apps that are off the edge in job
  `probe-public`, probed over the internet (compose.sh has already moved their monitoring alias to `.invalid`, so they
  resolve through public DNS), with today's labels, alert and status-page line. A per-app switch instead of the proposed
  `OWLETLY_EXTERNAL_HOSTS` list: `OWLETLY_EDGE_<APP>` already says which names are elsewhere, and a second list could
  disagree with it. The heartbeat's readiness URL became a variable in batch 5. **Not done:** the agents per host
  (vmagent, node-exporter, Fluent Bit remote-writing to the central store) and the worker's `/metrics` (EDGE-6) belong to
  the backend's hosts and processes (out of scope), and the web stack's own server is watched only from outside (its
  CPU, disk and logs are not collected: that needs an authenticated metrics and log ingest on `mon.`).
- **WEB-9, done.** Web hosting §8 "Change a web app's origin": what each app keeps per origin, that the same host name
  on another server keeps it, and the steps (drain every till first, serve both origins, a grace period with a notice,
  then the redirect).
- **EDGE-14, DEP-16, MOD-11, done.** security.md §9: `/public/v1/*` is 300/min, burst 60 (`httpx.DefaultPublicRate`; the
  doc said 60/min, burst 20) and the client address is batch 5's rule; deploy §10: images are pinned by digest and the
  brain's dependencies hash-locked, the edge has rate limits, the DNS tools know names hosted elsewhere; deploy §1.10
  and overview §7.3 list the roles (web stack, admin edge, api, worker, data, brain, voice) with DEP-3's, DEP-5's and
  DEP-7's constraints; overview §4's books row names its callers (connect, crm, pos; it said no module called them);
  ADR-0002's extraction path carries a note; the "CDN or load balancer in front" subsection is deploy §1.8 (batch 5).
- **MOD-1's guard test, done** (the change itself is out of scope). `TestOverviewListsEveryTransactionCoupledPort`
  (`services/core/internal/modules/all/kb_txports_test.go`) scans the modules' code for a port method called with a
  context carrying the caller's transaction (`db.WithTx` or a module's wrapper of it; through assignments and one
  function deep into the module's own helpers, matched by name) and fails when overview §10.3.1 leaves out a port or a
  caller, or names a port no module provides. It found fifteen ports (2026-12-28): `Orders`, `OrderDelivery`,
  `OrderRedaction`, `OrderReturns`, `Catalog`, `Inventory`, `Branches`, `Ledger`, `Invoicing`, `PaymentRefunds`,
  `TaxRegimes`, `Links`, `Vouchers`, `ChannelContactErasure` and `Workspace`, called so by checkout, connect, live, pos,
  sales and shield. `TestTxCoupledPortScan` pins the scan on a module written for it. §10.3's own check
  (`overviewPortRows`) now stops at a `####` heading.
- **Tests.** deploy: `test_web_stack_script` (web.sh with fakes: both layouts' derivations, the compose call, the reload,
  deploy's pull, signature and order, each bad setting, `compose.sh web`), `test_web_stack_compose_config`,
  `test_caddyfile_web_modes` (the API edge's `web`, `ops-api.` and remote-gate renderings, the web stack's edge in both
  layouts, typos), `test_web_stack_serves_both_layouts` (two compose projects on one host for real: a fixture
  owletly-web image, `web.sh up`, the API's edge in web mode with a stub core and gate; configured pages and header
  policy, same-origin API paths, the console's gate, the remote gate check on and off, `ops-api.`, a second release
  switched in one rename; the remote layout's edge asking the gate over the network and forwarding ops' API),
  `test_smoke_follows_the_dns_targets`, `test_dns_and_doctor_follow_the_target_map`, `test_gen_check_split_settings`;
  extended `test_probes_follow_the_edge_switches` (external probes, `web` keeps its alias) and
  `test_images_pinned_by_digest` (the web stack's Node); `test_shellcheck` covers the new scripts and validate.sh.
  `deploy/web/validate.sh` validates the web stack's Caddyfile in both layouts (19 checks). web: `headers.test.ts` (ops
  same-origin, its forwarded paths in every format), `edge.test.ts`; the reference files `deploy/web/hosts/ops/*`
  changed on purpose (ops' policy names no API; nginx, Caddy and Envoy forward the three paths). `web.Dockerfile` adapts
  the web renderings at build time.
- **Snapshots.** The API-shape snapshots are unchanged: no Go code outside tests changed, no route reads or answers
  anything new. The SDK and UI surfaces are unchanged.
- **Defaults.** With none of the new settings the bundled single host is exactly today's: the Caddyfile renders the same
  sites (`ops-api.` off, `auth.` as before), compose adds no network, monitoring probes the same six names, `dns.sh`
  prints the same records, `doctor.sh` checks the same certificates. What changed by default: the gate's rule lists
  `ops-api.<domain>` (a name nobody routes while it is off), and `smoke.sh` also checks that the API answers a
  browser's preflight from the console's origin (which today's deployment does).
- **Not done.** The gate's storage on Postgres (not needed, above); DEP-8's per-host agents and the web server's own
  metrics (above); a remote-layout rehearsal on a workstation (its edge needs public names for its certificates; the
  deploy tests serve it against a stub gate instead).

#### Review of batches 3 and 7 (2026-12-28): the gate behind a trusted proxy

The review found that a trusted proxy could let anyone past the gate. It also found two weaker points. All three are
fixed:

- **A forged `X-Forwarded-Host` opened the gate (security).** Caddy keeps the `X-Forwarded-Host` and `-Proto` a
  trusted proxy sends. On the web stack's edge that is `OWLETLY_WEB_TRUSTED_PROXIES`, for a CDN. On the API's edge it
  is `OWLETLY_EDGE_TRUSTED_PROXIES`, for a CDN, a load balancer or the web server (deploy §1.8, §1.10). A CDN usually
  passes a client's own header on. So `X-Forwarded-Host: auth.<domain>` reached the gate, which lets everyone open
  `auth.`, and the gated console, `ops.`, `ops-api.` and `mon.` were served to anyone. This was reproduced on Caddy
  2.11.9. Now every gate check names the visitor's own host and `https` whatever came in: the API edge's `gate`
  snippet, and the web stack's `gate_remote` and the ops API it forwards. The host is written as a regex replacement
  (`header_up X-Forwarded-Host ^.*$ {http.request.hostport}`), because Caddy warns on the plain form, which it takes
  for its default, and `validate.sh` fails on warnings. `{http.request.hostport}` keeps a non-default port, as Caddy's
  own value did.
- **The remote gate failed open when it was off (hardening).** With `OWLETLY_GATE_REMOTE` off,
  `auth.<domain>/api/authz/*` still answered outside callers about `auth.` itself (200). A web edge set up against it
  then let everyone in. Off now answers 403, so that edge serves nothing behind the gate. Nothing outside used the path:
  the API's edge asks `gate:9091` directly, and the gate's only authz endpoint is `forward-auth`.
- **`OWLETLY_GATE_CONSOLE` is set on two servers.** The API server's value decides and the web server's is applied.
  `smoke.sh` on the API server now checks a gated console that is off its edge through public DNS when
  `OWLETLY_DNS_APP` is unset and the name resolves. It also checks the 403 while the remote gate is off. `web.sh check`
  and `web.sh smoke` note a console served without the gate, and `web.sh smoke` asks the gate directly (it names a 403
  or a 200).
- **Tests.** The live test (`test_web_stack_serves_both_layouts`) now runs both edges with trusted proxies
  (`private_ranges`, and a control proves the test's peer is trusted). It sends forged `X-Forwarded-Host: auth.` and
  `-Proto: http` to `app.` and `ops-api.` on the API's edge and to `app.` and `ops.` on the web stack's edge. The web
  stack's edge now asks the API's edge over https (with the API edge's own CA), so the https forward-auth path and the
  ops API to `ops-api.` are exercised end to end. The stub gate refuses any scheme but https, as Authelia does.
  Removing either edge's pin fails the test. `test_caddyfile_web_modes` checks the pin on every gate check in both
  Caddyfiles and the 403 by default. `test_smoke_skips_apps_off_the_edge` covers the public-DNS check and the 403.
  `test_web_stack_script` covers the gate's own answer and the note.
- **Defaults.** The single host still serves the same sites. The gate check now names the visitor's host (as Caddy
  did without a trusted proxy) and `https` (every gated site is https). `auth.` refuses `/api/authz/*` from outside.
  The API-shape snapshots are unchanged.

#### Second review of batch T5 (2026-12-28): the web server's trust and the release switch

- **The web server is inside the admin trust boundary (documented).** The gate's session cookie is set on `<domain>`,
  so a web server, static host or CDN serving any name under it receives the admins' two-factor sessions. Replayed,
  they open `mon.` and pass the gate to `ops.` and `ops-api.`, where core's own checks still stand. Nothing in the
  split changes the cookie, and scoping it needs a parent domain for the admin names, which is the founders' DEP-7
  decision. So the rule is written down: ADR-0034 (a Bad consequence and §2), security.md ("The web server is inside
  the admin trust boundary"), deploy §1.10 step 1 (harden it like the admin edge), web hosting §3.2 (the Vercel
  project) and the web stack's `.env.example`. `test_caddyfile_web_modes` fails if either Caddyfile turns on
  `log_credentials`.
- **A release switch served new files under the old headers (fixed).** `activate.mjs` made the new release current
  in one rename. The edge's `root` (`/srv/owletly/<app>`) followed it at once, but Caddy reads each release's
  `site.caddy` only at a reload, which `web.sh` runs after `up` returns. In between, and for good if the reload
  failed, the new page went out with the previous release's CSP: a changed API origin was blocked by `connect-src`.
  Now `activate.mjs` writes `hosts/<app>/root.caddy` into each release (`root * /srv/owletly/releases/<id>/srv/<app>`)
  and the web stack's Caddyfile imports it after `site.caddy`. Each Caddy load therefore serves one release whole, and
  until the reload the previous one is served unchanged. A failed reload now names what is served and the commands
  that finish it (deploy §1.10). The live test makes a release current without a reload and checks that the page,
  the runtime file and the header policy are still the previous release's, then reloads and checks all three are the
  new one's. Removing the console's `root.caddy` import fails it, and `test_caddyfile_web_modes`, which checks that the
  last root on every served site is the pin. `test_web_stack_script` covers five failed tries and the message in both
  layouts.
- **Accepted as reported.** `OWLETLY_PROBE_EXTERNAL_APPS` instead of `OWLETLY_EXTERNAL_HOSTS` (DEP-8).
- **The smoke tests' API checks, against the real code.** `TestSmokePreflightMatchesCoreCORS`
  (`services/core/internal/modules/all`) reads the preflight from `smoke.sh` and `web.sh` (one each, and the same),
  checks that core routes that method and path, and sends it through `app.NewHandler` with compose's default CORS
  list. Each listed origin gets a 2xx and itself in `Access-Control-Allow-Origin`, and an unlisted one does not. The
  live deploy test sends `smoke.sh`'s bare `GET auth./api/authz/forward-auth` to the real API edge with the remote gate
  off and gets the 403. Still not run: the whole `smoke.sh` against a rehearsal (`rehearse.sh up`, then
  `rehearse.sh split`), too heavy for the build machine, and `hygiene.sh`, which needs commits.
