---
status: "accepted"
date: 2026-11-17
decision-makers: ["Platform architect"]
consulted: ["Frontend lead", "Module leads"]
informed: ["All engineers", "Integration partners"]
tags: [api, http, conventions]
---

# ADR-0015: REST/JSON API conventions — `/v1` versioning, snake_case, RFC 9457 problem+json, cursor pagination, `Idempotency-Key`

## Context and Problem Statement

owletly-core exposes APIs to three SPAs (console, ops, checkout), to `@owletly/sdk`, to merchants' own
integrations (API keys) and to providers (webhooks). With 13 modules built in parallel, inconsistent
error shapes, pagination styles and retry semantics would make the SDK and UIs brittle. Mobile clients
on Bangladeshi networks retry aggressively; a retried "create order" or "pay advance fee" must not
create duplicates. Which conventions are mandatory for every HTTP endpoint?

## Decision Drivers

* One predictable shape across modules (SDK generation, UI error handling).
* Safe retries on flaky mobile networks.
* Stable public contract with room to evolve.
* Tenant identity must not be spoofable via URL/body.
* Standards over invention.

## Considered Options

* Resource-oriented REST/JSON with URL major versioning `/v1`, snake_case, RFC 9457 errors, opaque cursor pagination, `Idempotency-Key` on creating POSTs
* GraphQL single endpoint
* gRPC (+ gRPC-Gateway for browsers)
* REST with ad-hoc per-module conventions

## Decision Outcome

Chosen option: **REST/JSON with the conventions below**, because it is simplest for browsers, webhooks,
partners and curl-based ops, and the conventions remove the ambiguity that made the alternatives attractive.

Conventions (contract §10 is binding; this ADR explains them):

* **Paths**: `/v1/{module}/…` (authenticated tenant API), `/public/v1/{module}/…` (unauthenticated,
  rate-limited, e.g. checkout pages), `/hooks/{module}/…` (provider webhooks, signature-verified),
  `/ops/v1/…` (platform admins), `/healthz`, `/readyz`, `/metrics`. Breaking changes ⇒ `/v2` for the
  affected module; additive changes (new fields, new endpoints) are non-breaking and clients must ignore unknown fields.
* **JSON**: `snake_case` keys; timestamps RFC 3339 UTC (`2026-11-17T08:30:00Z`); business dates
  `YYYY-MM-DD` interpreted in the tenant time zone (default `Asia/Dhaka`); money `<name>_minor` integer
  + `currency` (ADR-0007); quantities as decimal strings; IDs as UUIDv7 strings.
* **Errors**: `Content-Type: application/problem+json` per RFC 9457:
  `{type, title, status, detail, code, errors?}` where `code` is a stable machine string
  (`module_disabled`, `module_killed`, `validation_failed`, `insufficient_stock`, `idempotency_conflict`,
  `not_found`, `forbidden`, `rate_limited`, …) and `errors` lists field errors `[{field, code, message}]`.
  Status codes: 400 malformed, 401 unauthenticated, 403 forbidden/module_disabled, 404, 409 conflict/state
  transition, 422 validation, 429 rate-limited (with `Retry-After`), 503 module_killed/unavailable.
* **Pagination**: `?limit=` (default 50, max 200) and `?cursor=` (opaque, base64url of the last sort
  key) → `{"data": [...], "next_cursor": "…" | null}`. No offset pagination on large tables.
* **Idempotency**: `POST` endpoints that create resources honour `Idempotency-Key` (client-generated,
  ≤ 255 chars). Stored in `platform.idempotency_keys` for 24 h with a request hash and the response; a
  replay with the same key and same body returns the stored response; same key with a different body →
  `409 idempotency_conflict`; a concurrent in-flight duplicate → `409` with `Retry-After`.
* **Auth**: `Authorization: Bearer <jwt>` (claims `sub`, `tid`, `roles`, `pa`) or `Bearer owletly_sk_…`
  API keys. **Tenant comes from the credential only**, never from path/body/query (except `/ops/v1`
  where `tenant_id` query parameters address other tenants explicitly and are audited).
* **RBAC**: `httpx.Require("<module>.<resource>.<action>")`; permission keys declared in manifests.
* **Correlation**: `X-Request-Id` accepted/generated and propagated as event `CorrelationID`.

### Consequences

* Good, because one error handler, one paginator and one retry policy in `@owletly/sdk` serve all modules.
* Good, because retries are safe end-to-end (HTTP idempotency + event inbox + job unique keys).
* Bad, because clients that need deeply nested data make several requests (acceptable; BFF endpoints
  may be added per app if measured necessary).
* Bad, because idempotency storage adds a write per creating POST (24 h TTL purge job).

### Confirmation

* `httpx` unit tests: problem+json shape and content type; pagination limit bounds (0 → default, 500 →
  400 or clamped per implementation, documented); idempotency replay/conflict behaviours.
* Router test asserts every mounted module route sits under `/v1/{id}`, `/public/v1/{id}`, `/hooks/{id}` or `/ops/v1`.
* `@owletly/sdk` type tests compile against representative responses; reviewers reject camelCase JSON.
* Security test: a tenant-A token with a tenant-B id in the body cannot touch tenant B (RLS + handler ignores body tenant).

## Pros and Cons of the Options

### REST/JSON + conventions

* Good, because universal tooling, cacheable, webhook-friendly, easy to debug.
* Bad, because no built-in schema/typing (mitigated by `@owletly/sdk` types and JSON Schema for settings).

### GraphQL

* Good, because flexible client queries.
* Bad, because harder to secure per-field with RLS + RBAC, caching and rate-limiting by cost are
  complex, webhooks/public pages are still REST.

### gRPC

* Good, because strong typing and performance.
* Bad, because browsers need a gateway; partners and webhooks expect JSON; extra tooling.

### Ad-hoc per module

* Bad, because inconsistency multiplies client code and bugs.

## More Information

* RFC 9457 "Problem Details for HTTP APIs" (obsoletes RFC 7807). Contract §10.
* Decision log: D-016, D-023, D-031, D-032.
* Request bodies (`httpx.Decode`): a value its own type refuses (an empty or malformed id, a time that is not
  RFC 3339) is a `validation_failed` whose `errors` name the field by its JSON path, e.g. `lines[0].warehouse_id`
  with code `required` or `invalid_id`, not a body-level `invalid_json` (BUG-1040, 2026-12-19). The fields are
  listed in the order sent, at most 20. Finding them reads the body once (linear in its size) and looks at most 32
  containers (objects, arrays) deep: a refused value nested deeper gets a `$`-level answer (`invalid_id` for an id).
  A value of the wrong JSON type (`invalid_type`) names its field the same way, with bracketed indexes as module
  validators write them (`lines[1].qty`; before 2026-12-19 `lines.1.qty`). A body that ends before its JSON value
  does (cut short in transit, or fewer bytes than its `Content-Length`) stays a body-level `invalid_json`
  ("request body is incomplete…"), whatever values came before the cut: it names no field.
