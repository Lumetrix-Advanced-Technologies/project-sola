---
status: "accepted"
date: 2026-11-17
decision-makers: ["Platform architect", "Founders"]
consulted: ["Ops lead", "All module leads"]
informed: ["All engineers", "Support"]
tags: [ops, control-plane, operability]
---

# ADR-0014: Manifest-driven operations control plane (settings, flags, actions, kill switches, health — per module)

## Context and Problem Statement

The founders require "an operations dashboard which can be used to control every aspect of the end
product module by module". Owletly has 13 modules, each with tunables (Shield thresholds, voice retry
policy, live lock TTL, reorder rules, AI provider routing…), feature flags, operator actions (re-sync
courier statuses, replay events, rebuild embeddings, recompute profit), and failure modes that may need
an emergency stop (a misbehaving AI agent messaging customers, a courier API double-booking). A
hand-built admin page per module would lag behind the modules and drift. How do we make every module
operable from one console, consistently, without per-module UI work for the basics?

## Decision Drivers

* Coverage: anything an operator may need to tune at runtime is controllable (contract §4 rule 4).
* Consistency: same UX, validation, audit and permissions for every module.
* Safety: validation before apply, audit of every change, confirmation for dangerous actions, fast kill switches.
* Low marginal cost: a new module gets ops support by declaring a manifest.
* Per-tenant overrides on top of global defaults.

## Considered Options

* **Manifest-driven control plane**: modules declare settings (JSON Schema + defaults), flags, actions, events, metrics, health; `ops` module + `apps/ops` render and control them generically, plus custom panels
* Hand-built admin pages per module
* Generic database admin (pgAdmin/Retool-style CRUD over tables)
* Config files + redeploys (GitOps-only configuration)

## Decision Outcome

Chosen option: **manifest-driven control plane**, because the module manifest (contract §4) is already
the single description of a module; rendering ops UI from it guarantees coverage and consistency at
near-zero marginal cost, while still allowing custom panels where generic forms are not enough
(e.g. Shield calibration charts, outbox lag graphs).

Capabilities (endpoints in contract §11, under `/ops/v1`, platform admins only — JWT claim `pa=true`):

| Control | Source in manifest | Storage | Effect |
|---|---|---|---|
| Settings (global default + per-tenant override) | `Settings{Schema, Defaults}` | `platform.module_settings` | Validated against JSON Schema (santhosh-tekuri/jsonschema v6) before save; audited; read via `Settings.Effective` |
| Feature flags | `Flags[]` | `platform.feature_flags` | `Flags.Enabled(ctx, tenant, key)`; global or per-tenant |
| Module enablement per tenant | manifest `ID`, `DependsOn` | `platform.tenant_modules` | Guard returns `403 module_disabled`; enabling checks dependencies |
| Actions | `Actions[]` (`InputSchema`, `Dangerous`, `Scope`) | audit log | `POST modules/{id}/actions/{key}`; dangerous ones require `confirm: true` |
| Kill switch | every module | `platform.kill_switches` | Guard returns `503 module_killed`; module `Starter`s and subscribers pause |
| Health | `HealthChecker` | live | `ok/degraded/down` + details on `GET modules` |
| Observability | `Metrics[]`, `Publishes`, `Consumes` | Prometheus, outbox | Rendered per module; `GET metrics/summary`, `GET events/recent` |
| Jobs / outbox | platform | `platform.jobs`, `platform.outbox` | List, retry, replay |
| Incidents | platform | `platform.incidents` | Open/update/resolve; linked to `kb/logbook/incidents/` |
| Knowledge base | `kb/` | files (`OWLETLY_KB_DIR`) | Read-only markdown (ADR-0020) |

Kill-switch semantics: engaging is near-immediate (the guard may cache kill-switch state briefly;
propagation target ≤ 5 s across replicas — the ops implementation documents its actual bound),
audited with actor + reason, does **not** drop data (in-flight transactions finish; events stay in the
outbox; jobs stay queued), and is reversible. Procedure: `kb/runbooks/kill-switch.md`.

### Consequences

* Good, because every module is operable on day one with consistent UX, validation and audit.
* Good, because "no hard-coded constants" becomes enforceable: if it is not in the manifest, ops cannot see it.
* Good, because incidents can be mitigated in seconds (kill switch, flag off) without deploys.
* Bad, because the ops console is a high-value target: it can stop the business. Requires strong auth
  (platform admins only, MFA at the IdP level for production), audit, and least privilege (security.md §3).
* Bad, because JSON-Schema-generated forms are generic; complex settings need custom panels.
* Neutral, because settings changes are runtime data, not code; the audit log is the change history.

### Confirmation

* Ops integration tests: for every registered module, `GET /ops/v1/modules` returns the manifest; a
  settings PUT violating the schema returns `422` problem+json; a valid PUT is visible in
  `Settings.Effective` and creates an audit row; a dangerous action without `confirm: true` → `400`.
* Kill-switch test: engaging returns `503 module_killed` on `/v1/{id}/*` within the propagation bound;
  releasing restores service; audit rows exist for both.
* Review rule: new tunables must be manifest settings/flags (contract §4 rule 4).
* Manual drill each release: engage + release a kill switch in staging (runbook kill-switch.md).

## Pros and Cons of the Options

### Manifest-driven control plane

* Good, because coverage, consistency, low marginal cost, auditability.
* Bad, because generic UI limits; the console's power demands strong security.

### Hand-built admin pages

* Good, because tailored UX.
* Bad, because always behind the modules; inconsistent validation/audit; expensive.

### Generic DB admin

* Good, because instant.
* Bad, because bypasses domain invariants (ledger, state machines) and RLS assumptions; dangerous.

### Config files + redeploys

* Good, because reviewable in Git.
* Bad, because minutes-to-hours to react, no per-tenant tuning, no kill switch.

## More Information

* Contract §4 (Manifest), §10 (guard responses), §11 (ops endpoints).
* Runbooks: `kb/runbooks/kill-switch.md`, `kb/runbooks/incident-response.md`.
* Decision log: D-015.
