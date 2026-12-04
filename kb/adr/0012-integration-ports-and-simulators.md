---
status: "accepted"
date: 2026-11-17
decision-makers: ["Platform architect"]
consulted: ["Shield lead", "Closer lead", "Pulse lead"]
informed: ["All engineers", "QA", "Ops"]
tags: [integrations, testing, couriers, wallets, telephony]
---

# ADR-0012: Integration ports with simulators as first-class implementations (simulator mode is the default in dev/test)

## Context and Problem Statement

Owletly integrates with many external providers (contract §8): couriers (Steadfast, Pathao, RedX), mobile
wallets (bKash tokenized checkout, Nagad), telephony (SIP/PSTN gateway), Meta channels (Messenger,
Instagram, WhatsApp Cloud API), Meta Marketing API, and owletly-brain. Real sandboxes are incomplete,
rate-limited, require merchant credentials and approvals, and cannot easily produce the edge cases we
must handle (customer refuses at door, wallet payment times out, call goes to voicemail, webhook
arrives twice or out of order). Engineers (and agents) must be able to build and demo the full
quote-to-cash flow on a laptop. How should provider integrations be structured?

## Decision Drivers

* Full end-to-end flows must run locally and in CI with no external accounts.
* Deterministic, scriptable edge cases for tests (refusal, timeout, duplicate webhook).
* Production must use live adapters per tenant with per-tenant credentials.
* Accidental real-world side effects from dev (calling a real customer, booking a real parcel) must be impossible by default.
* Provider churn (new courier, new wallet) should not touch business modules.

## Considered Options

* Provider **interfaces per integration kind** with **simulator + live adapters**, selected by `integrations.Hub` from `OWLETLY_INTEGRATIONS_MODE` (default `simulator`) and per-tenant settings
* Live sandboxes only, mocks in unit tests
* HTTP-level mock servers (WireMock-style) for each provider
* Direct provider SDK calls inside modules

## Decision Outcome

Chosen option: **interfaces with simulators as first-class adapters**, because simulators give
deterministic, free, safe end-to-end behaviour (including failure modes) and the same interface is
implemented by live adapters, so business modules never know which one they use.

Rules:

1. `internal/integrations/<kind>/` defines the provider interface (contract §8 table), shared DTOs, a
   **simulator**, and live adapters (`steadfast`, `pathao`, `redx`, `bkash`, `nagad`, `messenger`,
   `instagram`, `whatsapp`, `meta` ads, generic `sip` telephony, `brain` HTTP).
2. `integrations.Hub` resolves an adapter per (tenant, kind, provider): global `OWLETLY_INTEGRATIONS_MODE`
   (`simulator` | `live`, default `simulator`) and tenant module settings (credentials, enabled
   providers). In `simulator` mode live adapters are never constructed — no real call can happen.
   In `live` mode a tenant without credentials for a provider gets an explicit `integration_not_configured` error.
3. Simulators are **deterministic and scriptable**: outcomes derive from input conventions documented in
   `kb/runbooks/integrations-simulator.md` (e.g. phone suffix selects courier history, delivery outcome,
   call result), from explicit test hooks, and from a seeded clock. They record calls (in memory, or in
   tables owned by the consuming module) so tests and the ops console can inspect them.
4. Simulators also emit the provider's **webhooks** (signed with the dev secret) through the real
   `/hooks/{module}` routes, so signature verification and idempotency paths are exercised.
5. Credentials are stored in module settings marked secret, encrypted at rest by the platform settings
   store, never logged, and shown masked in ops (contract §8).

### Consequences

* Good, because `docker compose up` + seed gives a complete demo: chat → order → risk → voice → courier → delivery/refusal → ledger.
* Good, because failure modes are testable on every CI run.
* Good, because adding a provider means one adapter, no module changes.
* Bad, because simulators can drift from real provider behaviour; each live adapter needs contract tests
  against recorded real responses and a periodic sandbox smoke test.
* Bad, because simulator code is product code to maintain (it ships, for demos and for tenant "test mode").

### Confirmation

* CI runs with `OWLETLY_INTEGRATIONS_MODE=simulator` (default) and must never require network access to providers.
* Hub unit test: in `simulator` mode, requesting any live adapter is impossible (returns the simulator).
* Each live adapter has fixture-based tests (recorded, scrubbed provider responses) for parse/sign/verify logic.
* Ops `GET /ops/v1/system` shows integrations mode; production deploy checklist asserts `live`
  (and staging asserts `simulator` unless explicitly overridden).

## Pros and Cons of the Options

### Interfaces + simulators + live adapters

* Good, because deterministic, safe, full-flow, provider-agnostic.
* Bad, because drift risk and maintenance.

### Live sandboxes only

* Good, because closest to reality.
* Bad, because flaky, slow, credential-gated, cannot reproduce edge cases on demand; unusable offline.

### HTTP-level mock servers

* Good, because exercises real HTTP code.
* Bad, because one more container per provider, less expressive for business scenarios; still needs
  scenario scripting. (Live adapters use recorded fixtures at this level instead.)

### Direct SDK calls in modules

* Bad, because couples business logic to vendors; untestable without network; violates contract §8.

## More Information

* Contract §8. Runbook: `kb/runbooks/integrations-simulator.md`.
* Decision log: D-013, D-026.
