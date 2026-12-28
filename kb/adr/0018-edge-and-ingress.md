---
status: "accepted"
date: 2026-11-17
decision-makers: ["Platform architect"]
consulted: ["Security reviewer", "Ops lead"]
informed: ["All engineers"]
supersedes: ["PRD v1 §System Architecture A (API Gateway (Envoy): JWT/OAuth, rate limiting, webhook validation)"]
tags: [edge, security, deployment]
---

# ADR-0018: Edge — Envoy or a managed load balancer only in production for TLS/routing; authentication, rate limiting and webhook verification live in owletly-core

## Context and Problem Statement

PRD v1 places an Envoy "API Gateway" in front of all services, responsible for TLS termination, JWT/OAuth
authentication, IP rate limiting and webhook validation for Meta endpoints. With a modular monolith
(ADR-0002) the gateway would front essentially one service. Splitting security logic between gateway
configuration and application code creates two places to get wrong, and makes dev/test environments
(no gateway) behave differently from production — the classic way security checks silently go missing.
Where do TLS, routing, authentication, rate limiting and webhook verification live?

## Decision Drivers

* Security controls must run identically in dev, test and production (testable in CI).
* Tenant-aware decisions (tenant from credential, per-tenant/per-key rate limits, RBAC, module guard)
  require application context the edge does not have.
* Webhook signature verification needs the raw body and per-tenant/app secrets known to the module.
* Production still needs TLS, HTTP/2, request size limits, coarse DDoS protection and static hosting.
* Minimise components to operate.

## Considered Options

* Thin edge in production only (**Envoy or managed L7 load balancer/CDN**): TLS, routing, HTTP/2, coarse IP limits, body-size caps; **auth, fine-grained rate limiting, webhook verification in owletly-core middleware**
* Full API gateway (Envoy/Kong) doing JWT validation, rate limiting and webhook validation (PRD v1)
* No edge at all (owletly-core terminates TLS on the internet)

## Decision Outcome

Chosen option: **thin production edge; security logic in owletly-core**, because the controls that
protect tenants depend on application context, must be unit/integration-tested, and must be present in
every environment, while TLS and coarse traffic shaping are commodity edge functions.

Split of responsibilities:

| Concern | Edge (prod only) | owletly-core |
|---|---|---|
| TLS termination, HTTP/2, HSTS | ✔ | — (plain HTTP behind the LB; `X-Forwarded-*` trusted only from the LB CIDR) |
| Routing `api.` / `pay.` (checkout) / `ops.` hosts, static SPA hosting | ✔ (CDN/object storage for SPAs) | — |
| Coarse IP rate limit / DDoS / WAF basics | ✔ | — |
| Request body size cap | ✔ (outer) | ✔ (per route, e.g. 1 MB webhooks) |
| JWT/API-key authentication, tenant resolution, RBAC | — | ✔ `httpx` middleware |
| Module enabled / kill-switch guard | — | ✔ |
| Fine-grained rate limits (per tenant, per API key, per public link, per IP on `/public`) | — | ✔ Redis token buckets (in-memory fallback) |
| Webhook signature verification (Meta, wallets, couriers, telephony) | — | ✔ in each module's `HookRouter` (ADR-0013) |
| CORS | — | ✔ from `OWLETLY_CORS_ORIGINS` |
| Ops console network restriction | ✔ (IP allow-list/VPN/zero-trust proxy) | ✔ (`pa` claim) |

Deployment targets: Kubernetes (ingress-nginx/Envoy Gateway or cloud LB) or VMs behind a managed LB;
either is acceptable because the edge holds no business logic.

### Consequences

* Good, because every security control is in Go code with tests and runs in dev/CI.
* Good, because one fewer component with complex config (no JWT/rate-limit policy in YAML).
* Good, because edge can be swapped (Envoy ↔ cloud LB ↔ Cloudflare) without app changes.
* Bad, because abusive traffic reaches owletly-core before fine-grained limits apply; mitigated by
  coarse edge limits and cheap early rejection (rate limiter before auth lookups/DB access).
* Bad, because owletly-core must correctly handle proxy headers (trust boundary configuration).

### Confirmation

* `httpx` tests: unauthenticated → 401; wrong tenant → RLS empty/403; rate limiter returns 429 with
  `Retry-After`; `X-Forwarded-For` ignored unless from trusted proxy CIDR. As built (2026-12-28, hosting-topology
  EDGE-1): `OWLETLY_TRUSTED_PROXIES` (default loopback and private) and `OWLETLY_CLIENT_IP_HEADER`, X-Forwarded-For
  read from the right past the trusted proxies (`TestClientIPBehindProxies`); the bundled Caddy's own
  `trusted_proxies` for a CDN in front of it (`OWLETLY_EDGE_TRUSTED_PROXIES`).
* Module webhook tests per ADR-0013 run in CI without any gateway.
* Production readiness checklist: edge terminates TLS with HSTS; ops host restricted; body-size caps set.

## Pros and Cons of the Options

### Thin edge + security in core

* Good, because testable, context-aware, environment-consistent.
* Bad, because core must defend itself against volume beyond the edge's coarse limits.

### Full API gateway (PRD v1)

* Good, because centralised policy, offloads work from the app.
* Bad, because tenant-aware authorisation still needs the app; duplicated logic; dev/prod divergence;
  webhook HMAC with raw body and per-tenant secrets is awkward at the gateway.

### No edge

* Bad, because TLS certificates, HTTP/2 tuning and DDoS exposure handled by the app process; no static hosting.

## More Information

* Contract §10 (auth, guard), §13 (security bar). Security: `kb/architecture/security.md`.
* Deployment view: `kb/architecture/overview.md` §7. Decision log: D-019.
