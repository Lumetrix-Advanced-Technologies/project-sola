---
status: "accepted"
date: 2026-12-28
decision-makers: ["Founder (2026-12-28: \"just make the front end and back end separate\")", "Platform architect"]
consulted: ["The hosting-topology audit (web, edge, modules and deploy auditors)", "Security reviewer (the gate, ops)"]
informed: ["All engineers", "Operators"]
supersedes: []
superseded-by: ""
tags: [deployment, hosting, edge, gate, web, ops, topology]
---

# ADR-0034: The front end and the back end hosted apart

> **Accepted 2026-12-28**: the founder's decision of that day, which narrowed the hosting-topology audit
> ([hosting-topology.md](../architecture/hosting-topology.md)) to its first question. Built on `chore/hosting-topology`
> in batches 1, 2, 5 and 6 (cross-origin CORS, every public URL a setting, the API behind a load balancer, the web apps
> built once and pointed at any API) and T5 (the web stack, the API stack without web apps, the gate across servers, ops
> on either, the DNS target map, the probes from outside). The operator's steps are
> [deploy §1.10](../runbooks/deploy.md#110-the-front-end-and-the-back-end-on-separate-servers-the-web-stack).

## Context and Problem Statement

Owletly runs on one VPS behind one Caddy (ADR-0026). The owletly-web image is that Caddy and the four web apps baked into
it (the site, the console, ops and the checkout), so a front-end release is an edge release, the apps cannot sit on
another server or a CDN, and the edge cannot be the API's alone. The founders asked whether the front end and the back
end can run on separate servers, and whether the backend's modules can too. The audit answered the first with "yes,
with fixes" and the second with "not today": nine modules share database transactions by design (ADR-0002), the
alpha's simulator mode forces one process, and the deploy layer assumes one host. The founder then decided: **just make
the front end and back end separate**. How are the web apps deployed apart from the API, on another server, as a
second project on the same host or on a static host, while the alpha's console keeps its sign-in gate (A-14) and ops
keeps its own (A-13)?

## Decision Drivers

* The web apps are an independent deployment: their own edge, their own release step, any API URL, no rebuild.
* Today's single-host deployment keeps working unchanged: every new setting defaults to today's behaviour.
* The alpha's console stays behind the self-hosted gate (A-14) wherever it is served, unless the founders decide
  otherwise (hosting-topology DEP-7); ops stays behind it always (A-13) and same-origin with its API.
* One gate: its accounts, sessions and TOTP devices are on the API server (local SQLite and Redis); a second gate would
  split them.
* The same bytes everywhere: the edge image, a static host and the web stack serve one build (batch 6's archives).
* A team of two operates it: no service mesh, no second database, no distributed transactions.
* Out of scope by the founder: module groups, multi-process and simulator-mode changes, splitting the backend across
  hosts, per-module services.

## Considered Options

* **A web stack of its own** (`deploy/web/stack`): the owletly-web image's own files on an edge of their own, configured
  for the API at deploy time; the API stack (`deploy/prod`) can drop every web app; both can still share one host as two
  compose projects; static hosts serve the same archives (chosen)
* Static hosts and CDNs only, with no edge of our own for the front end
* Keep the combined edge (the status quo)
* Split the backend too: module groups or per-module services

For the gate across servers:

* The web stack's Caddy asks the API server's gate over https (`forward_auth` to `auth.<domain>`) (chosen)
* A second gate on the web server
* Core's own access list alone (no gate in front of the console)

For ops:

* Same-origin on the API server's edge, behind the gate: the default (chosen), with the web stack as an option that
  forwards the ops API to a gated `ops-api.<domain>`
* Cross-origin from the web stack to `api.<domain>`

## Decision Outcome

Chosen: **a web stack of its own**, the gate asked **over https**, ops **same-origin by default** with the web stack as an
option.

### 1. Two stacks

* **The API stack** (`deploy/prod`) keeps core's api and worker, the brain, the data services, the gate, monitoring,
  the status page and the slots. Each web app's site block is optional (`OWLETLY_EDGE_SITE`, `_CONSOLE`, `_OPS`,
  `_CHECKOUT`: `on`, the default; `off`; or `web`, the web stack on this host). All four `off` is an API-only edge; the
  site, the console and the checkout `off` is the **admin edge** of a split deployment.
* **The web stack** (`deploy/web/stack`, `web.sh`) serves the console, the checkout and the site, and ops when asked.
  Its files are the owletly-web image's own (the release's bytes): `stage` copies them into a new release directory,
  `configure` runs `deploy/web/configure.mjs` on them for the API (batch 6's runtime file, the page's API tag, every
  `connect-src`, the console's service-worker entry) and makes the release current in one rename, and `edge` (the same
  image's Caddy) serves it with each app's own generated headers. `web.sh deploy <tag>` verifies the image's signature as
  `deploy.sh` does.
* **Layouts**: *combined* (the default, unchanged); *two stacks on one host* (`OWLETLY_EDGE_<APP>=web`; `compose.sh
  web up -d` runs the web stack's `local` layout as a second compose project; the API's edge keeps the names, the
  certificates, the gate and the API routes, so the checkout and ops stay same-origin; `deploy.sh` brings it up with each
  release); *the web stack on another server* (its `remote` layout: its own Caddy and certificates, the console and the
  checkout cross-origin to `api.`); *a static host or a CDN* for the ungated apps (the release archives).

### 2. The gate across servers

The web stack's edge asks the API server's gate with `forward_auth` over https (`auth.<domain>/api/authz/forward-auth`),
passing the visitor's cookie and naming the visitor's host, scheme, path and method in `X-Forwarded-*`. With
`OWLETLY_GATE_REMOTE=on` the API's `auth.` site passes those headers to the gate as they came (by default Caddy would
replace them with `auth.`'s own name, and the gate, which lets everyone open `auth.`, would let everyone in: `smoke.sh`
checks it). Each edge names the visitor's own host and `https` in its gate checks, whatever a proxy it trusts (a CDN,
a load balancer, the web server) sent. Otherwise a client's `X-Forwarded-Host: auth.<domain>` would be let in. Off
(the default), `auth.` refuses outside checks with 403. The gate's session cookie is already set on the parent
domain, so it reaches `app.<domain>` on any server; the gated console must be `app.<OWLETLY_DOMAIN>`. The web edge
fails closed while the gate does not answer or refuses it. `OWLETLY_GATE_CONSOLE` is set on both servers. The API
server's value decides, and its `smoke.sh` checks `app.` where browsers reach it. The web server's value is applied,
and `web.sh` notes when it is off. A static host
or a CDN cannot ask the gate: a console there has only core's own access list ([alpha §5](../runbooks/alpha.md#5-the-console-access-list-a-14)),
which remains the founders' decision (DEP-7); `gen-secrets.sh --check` refuses the gated console off the API's edge
unless the remote gate is on. Because the cookie is on the parent domain, the web server sees the admins' sessions
and is trusted like the admin edge (Consequences).

### 3. Ops

Ops stays on the API server's edge, same-origin and behind the gate (A-13): the default, which the audit recommended.
Its reference host configs are rendered same-origin, forwarding `/ops`, `/v1` and `/public` (WEB-3, EDGE-4, DEP-5). The
web stack may serve ops instead (`OWLETLY_WEB_OPS=on`): it gates `ops.<domain>` through the same gate and forwards the ops
API to the API server's `ops-api.<domain>` (`OWLETLY_EDGE_OPS_API=on`), gated again there, with the visitor's cookie. Ops
stays same-origin in the browser and needs no credentialed CORS; core's platform-admin, operator-MFA and
`OWLETLY_OPS_ALLOWED_CIDRS` checks still decide.

### 4. The backend stays one process group

The modules keep running in one binary on one database. The ports called inside a caller's transaction
([overview §10.3.1](../architecture/overview.md#1031-transaction-coupled-ports-hosting-topology-mod-1-adr-0034), kept
current by `TestOverviewListsEveryTransactionCoupledPort`) cannot become network calls without sagas; module groups and
per-module services are a later decision on a measured need (hosting-topology §5, stage 2). ADR-0002's extraction path
carries a note saying so.

### 5. Around it

The DNS tools read one target map (`OWLETLY_DNS_<NAME>`: this server, another server's address, a CNAME, external) and a
CAA issuer list (`OWLETLY_CAA_ISSUERS`) (DEP-13). `doctor.sh` and `smoke.sh` check each name where it points. Monitoring
probes the apps hosted elsewhere over the internet when asked (`OWLETLY_PROBE_EXTERNAL_APPS`, DEP-8). The roles and
what stays together are in [overview §7.3](../architecture/overview.md#73-hosting-roles-adr-0034) and deploy §1.10.
Changing an app's origin starts with draining the tills' offline queues ([web hosting §8](../runbooks/web-hosting.md#8-change-a-web-apps-origin)).

### Consequences

* Good, because a front-end release no longer has to be an edge release, and the apps can move to another server, a
  second project on the same host or a static host with settings, not code.
* Good, because the alpha's console keeps its gate on another server, with one set of accounts and TOTP devices.
* Good, because every app is served from the release's own bytes, configured, never rebuilt.
* Good, because the defaults are today's: with no new setting the bundled single host serves, probes, checks and
  smoke-tests exactly as before.
* Bad, because the gate's availability now also decides whether the remote console loads (it fails closed), and each
  gated page costs a round trip to the API server.
* Bad, because a split adds a second server to watch: its names are probed and checked from the API server, but its
  CPU, disk and logs are not collected (DEP-8's per-host agents need a metrics and log ingest; left for later).
* Bad, because ops on the web stack sees core through a proxy: core's ops network allow-list sees the web server unless
  the API's edge trusts it.
* Bad, because whatever serves a name under `<domain>` joins the admin trust boundary. The gate's session cookie
  (`owletly_gate`) is set on `<domain>` so that `app.` gets it on any server, and so the browser also sends it with
  every request to `app.`, `pay.`, the apex and `www.`. The web server therefore receives the admins' two-factor
  sessions (and, with `OWLETLY_WEB_OPS=on`, forwards them to `ops-api.`), and so would a static host or a CDN serving
  one of those names, such as the planned Vercel site on the apex. Whoever controls that server can replay the sessions:
  against `mon.` (Grafana trusts the gate's user and has nothing behind it) and against `ops.` and `ops-api.` at the
  gate (core's platform-admin, operator-MFA and network checks still stand behind ops). Such a server must be patched,
  hardened and access-controlled like the admin edge, and only hosts trusted that much may serve a name under
  `<domain>`. Scoping the admin names to a parent domain of their own would keep the admins' sessions off the web
  server. That is not done: the gated console still needs a cookie on `app.`, so it belongs with the founders' DEP-7
  decision (review of batch T5, 2026-12-28).
* Neutral, because the backend stays one process group: horizontal scaling remains replicating the whole binary.

### Confirmation

* `deploy/prod/tests/run.sh`: the API edge's split modes adapted (`web` per app, `ops-api.`, the remote gate check);
  the web stack's edge in both layouts; the web stack served for real as a second compose project behind the API's edge
  with a stub core and gate (configured files and header policy, same-origin API paths, the gate, a release switched in
  one rename and served whole: before Caddy reloads the previous release's files and headers, after it the new one's) and its remote edge asking the gate over the network; `web.sh` with fakes; the compose files of both
  stacks; `gen-secrets.sh --check`; `dns.sh`, `doctor.sh` and `smoke.sh` on the target map; the probes.
* `deploy/web/validate.sh`: the reference host configs (ops same-origin with its API forwarded) and the web stack's
  Caddyfile in both layouts.
* `services/core/internal/modules/all`: the transaction-coupled ports are listed (§4), and the smoke tests' CORS
  preflight is answered by core's real router (`TestSmokePreflightMatchesCoreCORS`).

## Pros and Cons of the Options

### A web stack of its own (chosen)

* Good, because it serves the gated console and ops on any server, which no static host can.
* Good, because it reuses the edge image, its headers and its signature: nothing new to build or sign.
* Bad, because it is one more compose project to run (`web.sh`), on its own server or the same host.

### Static hosts and CDNs only

* Good, because there is no server to run for the front end.
* Bad, because the alpha's console would lose its gate and ops could not move at all (no proxy for its API).

### Keep the combined edge

* Good, because nothing changes.
* Bad, because a front-end release stays an edge release and the API's edge cannot run alone.

### Split the backend too

* Bad, because the transaction cluster would need sagas, the simulator a shared state, the deploy layer per-host roles:
  left out by the founder.

### A second gate on the web server

* Bad, because accounts, sessions and TOTP devices would be split across two gates (local storage), and two allow-lists
  would drift.

### Core's own access list alone

* Good, because a CDN could then serve the console.
* Bad, because it removes A-14's second line before the founders decide it (DEP-7).

### Ops cross-origin to `api.`

* Bad, because `api.` would have to serve `/ops` and the gate's cookie would need credentialed CORS from `ops.`, which
  weakens both A-13 and the API's "never `/ops`" rule.

## More Information

* [hosting-topology.md](../architecture/hosting-topology.md): the audit, every finding's status and §8's log.
* [deploy §1.9, §1.10](../runbooks/deploy.md#110-the-front-end-and-the-back-end-on-separate-servers-the-web-stack),
  [web hosting §3.4, §8](../runbooks/web-hosting.md#34-the-web-stack-the-apps-on-an-edge-of-their-own).
* Builds on ADR-0016 (three static SPAs), ADR-0018 (thin edge) and ADR-0026 (one VPS, the gate); amends ADR-0002's
  extraction path with a note.
