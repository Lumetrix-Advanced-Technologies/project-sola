# Changelog

All notable changes to Sola are recorded here. The format follows [Keep a Changelog 1.1](https://keepachangelog.com/en/1.1.0/);
versions follow [Semantic Versioning](https://semver.org/) once the first release is cut. Conventions: [`README.md`](README.md) §4.5.

How to use it: add a line under `[Unreleased]` in the **same change** that alters behaviour, prefixed with the area in
parentheses (`(books)`, `(kb)`, `(platform)` …) and a link to the ADR, bug or decision where one exists. At release,
move the entries under a dated version heading. Dates are Asia/Dhaka calendar days.

## [Unreleased]

### Genesis v0.1 — 2026-11-17 … 2026-11-18

Sola's first design baseline. No release has been cut and nothing is deployed; the repository has no commit yet.

#### Added

* (kb) **Knowledge base** created in `kb/` ([ADR-0020](adr/0020-knowledge-base-as-code.md)): [`README.md`](README.md) index and conventions;
  **ADRs 0001–0020** in MADR 4 ([`adr/`](adr/0000-template.md)); [decision log](decisions/decision-log.md) with **D-001…D-067**;
  [bug log](logbook/bugs.md) with **BUG-0001…BUG-0019**; [incident index, severity matrix and postmortem template](logbook/incidents/README.md);
  seven [runbooks](runbooks/local-dev.md) (local-dev, migrations, outbox-and-events, jobs, kill-switch, integrations-simulator,
  incident-response); this changelog.
* (architecture) **[Architecture contract](architecture/00-architecture-contract.md)** (binding): product family → modules, repository layout,
  stack and ports, module system (`Manifest`, capability interfaces, `Deps`), data conventions, events, ports, integrations,
  sola-brain API, HTTP conventions, ops control plane, KB rules, quality bar.
* (architecture) [C4 overview](architecture/overview.md) (context, containers, components, module dependency graph, four runtime flows,
  deployment, scaling, quality targets), [security architecture](architecture/security.md) (STRIDE per container, tenancy, webhook and
  link verification, PII, LLM prompt injection), [AI architecture](architecture/ai.md), [data model](architecture/data-model.md),
  [event catalog](architecture/event-catalog.md) (all events `planned`), [module doc template](architecture/modules/README.md).
* (shield) **[Shield Risk Score v2 (SRS-2)](architecture/fraud-scoring.md)** — binding specification with 33 test vectors (T01–T33), verification
  state machine, advance-fee rules, calibration plan and fairness notes ([ADR-0009](adr/0009-shield-risk-score-v2.md)).
* (product) [PRD v2](product/prd-v2.md), [roadmap](product/roadmap.md), [glossary](product/glossary.md),
  [competitive analysis vs Odoo](product/competitive-analysis-odoo.md) and the [evaluation of PRD v1](product/evaluation-v1.md)
  (scorecard, findings E-*, remediation map). The original PRD v1 and its diagrams are kept as history ([`product/prd-v1-original.md`](product/prd-v1-original.md)).
* (brand) [Brand guidelines and evaluation](brand/brand-guidelines.md): the flat `s●la` family adopted as the master identity
  ([ADR-0017](adr/0017-brand-system-flat-family.md)); source art, generated logos and design tokens in the repository-root `brand/` directory.
* (workspace) Foundations present in the repository at genesis, owned by their teams and **not yet verified by the KB owner**:
  `docker-compose.yml` (Postgres 17 + pgvector, Redis, NATS JetStream); `services/core` platform packages, integration ports and simulators;
  `services/brain` (FastAPI, deterministic fallback, optional Claude); frontend workspaces `apps/console`, `apps/ops`, `apps/checkout`,
  `packages/ui`, `packages/sdk`. Each team records its behaviour changes here as they land.

#### Changed

* (kb) **2026-11-18 — pre-merge corrections to the genesis set** (decision [D-045](decisions/decision-log.md); allowed because no commit exists yet,
  [`README.md`](README.md) §4.1 rule 6): SRS-2 monotonicity invariant restated with boundary vectors T30–T33 ([BUG-0011](logbook/bugs.md));
  auto-cancel on advance-fee expiry replaced by `advance_fee_expired_action` (default `manual_review`), `dispatch_sla_hours` and
  `advance_fee_cap_minor` ([BUG-0012](logbook/bugs.md), D-046); 730-day recency weight corrected to 0.0601 ([BUG-0013](logbook/bugs.md));
  `fraud-scoring.md` sections renumbered so citations resolve ([BUG-0014](logbook/bugs.md)); production database role model and startup check
  specified ([BUG-0015](logbook/bugs.md), D-055); order events defined as `sales.order.<status>` with no `confirmed` event
  ([BUG-0016](logbook/bugs.md), D-047); RLS policy text uses `nullif(current_setting(…), '')` ([BUG-0017](logbook/bugs.md)).
* (kb) Kill-switch release in `overview.md` §6.4 corrected to match the implemented table ([BUG-0018](logbook/bugs.md), D-064); event names in the catalog
  written in full; cross-reference and status corrections ([BUG-0019](logbook/bugs.md), D-067).
* (product) PRD v1 decisions superseded by the genesis ADRs: microservices → modular monolith ([ADR-0002](adr/0002-go-modular-monolith.md)),
  salted SHA-256 → HMAC pseudonymisation ([ADR-0010](adr/0010-phone-pseudonymisation-hmac.md)), the v1 fraud formula → SRS-2 ([ADR-0009](adr/0009-shield-risk-score-v2.md)),
  Asynq/Redis → Postgres `SKIP LOCKED` jobs ([ADR-0006](adr/0006-postgres-skip-locked-job-queue.md)), "Project X Mark 2" naming retired ([ADR-0017](adr/0017-brand-system-flat-family.md)).

#### Fixed

* (spec) Ten specification defects found in PRD v1 are logged and fixed **in design**: BUG-0001 blacklist weight, BUG-0002 cold start,
  BUG-0003 loyal customers, BUG-0004 phone hashing, BUG-0005 global unique phone, BUG-0006 no order lines, BUG-0007 money type,
  BUG-0008 product name, BUG-0009 seasonal wrap-around, BUG-0010 order statuses ([bug log](logbook/bugs.md)).

#### Security

* (platform) Security baseline defined in design: forced row-level security with a non-superuser runtime role ([ADR-0003](adr/0003-postgres-schema-per-module-forced-rls.md)),
  HMAC phone pseudonymisation with a server-side pepper and minimum-merchant thresholds ([ADR-0010](adr/0010-phone-pseudonymisation-hmac.md)),
  `X-Hub-Signature-256` verification for all Meta webhooks ([ADR-0013](adr/0013-official-meta-cloud-apis-only.md)), signed expiring public links,
  LLM prompt-injection controls and the facts-only guardrail ([`security.md`](architecture/security.md) §8, [ADR-0011](adr/0011-sola-brain-ai-service.md)).
* (platform) **Known open item:** [BUG-0015](logbook/bugs.md) — the production database login role and the startup check that verifies
  `current_user` **and** `session_user` are not yet implemented; production deployment is blocked until they are.

#### Known gaps (tracked, not hidden)

* The Go CLI (`cmd/sola`, `cmd/sola-core`), the root `Makefile` and `.env.example` were not present when the runbooks were written; commands in
  [`runbooks/local-dev.md`](runbooks/local-dev.md) follow the contract and must be confirmed against the implementation.
* `scripts/kb-lint` (link, ADR front-matter and event-catalog checks, [`README.md`](README.md) §7) does not exist yet; reviewers check by hand.
* Module docs under `architecture/modules/` are written by the module teams as the modules land.
* Contract §6/§7 alignment (`sales.order.confirmed` example; the `voice_confirming → advance_required` transition of D-044) awaits the next contract revision (ADR required).

## Release template

```markdown
## [x.y.z] - YYYY-MM-DD

### Added
### Changed
### Deprecated
### Removed
### Fixed
### Security
```

[Unreleased]: #unreleased
