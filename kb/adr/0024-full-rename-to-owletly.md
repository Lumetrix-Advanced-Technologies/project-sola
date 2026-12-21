---
status: "accepted"
date: 2026-12-04
accepted: 2026-12-04
decision-makers: ["Founders", "Platform architect"]
consulted: ["Backend lead", "Frontend lead", "AI lead", "Payments lead"]
informed: ["All engineers"]
amends: ["ADR-0023 §6"]
tags: [naming, rename, identifiers, developer-experience]
---

# ADR-0024: Full rename: every internal identifier carries the Owletly name

## Context and Problem Statement

ADR-0023 renamed everything people see and deliberately kept the former code name in internal identifiers (D-664):
the Go module path, settings prefix, service, binary and package names, the database and its roles, event subjects,
credential prefixes, headers and storage keys. It treated a mechanical rename as a separate future job.

On 2026-12-04 the founders answered decision-report item B-05: "rename any instance" of the former name (D-738). The
product has not launched: no merchant holds an API key, no provider has stored our identifiers in production, and every
database is a development or throw-away test database. The question is how far the rename goes and what it costs.

## Decision Drivers

* The founders' answer (D-738) and one name for engineers, operators, logs and dashboards.
* Before launch a rename is cheap; after launch, every identifier that reaches a provider, a merchant integration or a stored
  credential has to stay compatible.
* Append-only records must stay true to what was written (KB README §4.1).
* Provider limits (Nagad order ids are at most 20 characters).

## Considered Options

1. **Rename everything, with no aliases for the old names** (chosen).
2. Rename, but keep the old names working as aliases: `SOLA_*` settings, the old API key prefix, headers and JWT issuer.
3. Keep ADR-0023 §6 as it is.

## Decision Outcome

Chosen option: **1**. Before launch nothing outside the repository depends on the old names, so aliases would only
keep the old name alive in code.

| Area | Now |
|---|---|
| Go module | `github.com/patihash/owletly/core`; binaries `owletly-core` and the `owletly` CLI (`cmd/owletly-core`, `cmd/owletly`) |
| Settings | `OWLETLY_*` (brain: `OWLETLY_BRAIN_*`; web: `VITE_OWLETLY_API_URL`) |
| Brain | service `owletly-brain`, Python package `owletly_brain`, embedding id `owletly-hash-384-v1` |
| Web packages | `@owletly/ui`, `@owletly/sdk`, `@owletly/console`, `@owletly/ops`, `@owletly/checkout`; `OwletlyClient`, `useOwletlyQuery`, `useOwletlyMutation`, `OwletlyProvider` |
| Infrastructure | Compose project `owletly`; database `owletly`, owner `owletly`, runtime role `owletly_app`; test databases `owletly_t_*` |
| Events | stream `OWLETLY`, subjects `owletly.<type>` |
| Credentials and signatures | API keys `owletly_sk_…`; JWT issuer `owletly`; headers `X-Owletly-Signature`, `X-Owletly-Event-Id`, `X-Owletly-Hook-Token`, `X-Owletly-Simulator` |
| Payments | idempotency keys `owletly:<tenant>:<purpose>:<ref>:<attempt>[:<op>]`; provider metadata keys `owletly_*`; Nagad order ids `OWL` + 16 hex (≤ 20 characters) |
| Stored values | billing collection `owletly_managed`; refund origin `owletly` |
| Observability | metrics `owletly_*`; database application name `owletly-core:<role>` |
| Browser | storage keys `owletly.*`, event `owletly:navigate`, CSS motion classes `owletly-*` |
| Invoices | `OWL-BD-…` / `OWL-INT-…` (D-736) |

The rename was applied by a script that skips the records listed below and then reviewed by hand. Sentences about the
rename itself keep the former name. Tests that guard against the former name coming back spell it in parts, so the
repository never spells it whole outside the records.

**Records that keep the former name as written:** `kb/decisions/decision-log.md`, `kb/logbook/`, changelog entries
before v0.5.1, the PRD v1 mirror and the original draft (`Project SOLA Draft.docx`), the superseded brand
ADR-0017, ADR-0023 (it is about the name), and the archived identity in `brand/legacy-sola/`. Other dated records (ADR
bodies, research, the v1 evaluation, the founders' questions) were renamed mechanically and carry a naming note. This
rename is the one sanctioned edit of accepted ADR bodies.

### Consequences

* Good: one name across code, logs, metrics, dashboards and documents; new engineers never meet the old name.
* Good: no compatibility code to remove later.
* Bad, accepted: development databases, sessions, API keys and NATS streams from before the rename are not carried over.
  The dev stack now runs as Compose project `owletly` with a fresh `owletly` database (migrate and seed). The old
  containers were removed but their volumes (`sola_sola_pg`, `sola_sola_nats`) were kept untouched. Delete them with
  `docker volume rm` once nobody needs them.
* Bad, accepted: the repository on GitHub, the local checkout folder (`Project SOLA`) and the two `.docx` files at the root
  keep their names until the team renames them. The account names at external providers (bKash, Nagad, SSLCommerz, Stripe,
  Meta) are renamed by the team (D-738).

### Confirmation

`go build ./...`, `go vet ./...`, the full Go suite (45 packages), `make e2e` (20 scenarios), brain `pytest` (435) and
`ruff`, web typecheck, lint, tests and production builds, all on the renamed stack (2026-12-04). A repository-wide
search for the former name outside the records finds only sentences about the rename.

## More Information

Supersedes the "kept on purpose" list of [ADR-0023 §6](0023-rebrand-to-owletly.md) and D-664. Decisions: D-735 to
D-738 (founders' answers to report items B-02 to B-05).

**Note (2026-12-05, BUG-0650).** The Word edition of PRD v2 no longer keeps the former name: it is generated from
[`kb/product/prd-v2.md`](../product/prd-v2.md) as `owletly PRD v2.docx` at the repository root by
`kb/product/tools/prd_docx.py`, and the hand-made `Project SOLA PRD v2.docx` was removed. `Project SOLA Draft.docx`,
the founders' original input, stays unchanged as a record, like the repository and the checkout folder. How the name
is capitalised is still open (founders' question B-01); [`name-casing-inventory.md`](../product/name-casing-inventory.md)
counts every spelling and lists the change each answer needs.

**Note (2026-12-19, BUG-0651).** The founders answered B-01 on 2026-12-07 ([D-1081](../decisions/decision-log.md)): the
name is written **Owletly** in text everywhere, and the public issuer is "Lumetrix · Owletly team". The product strings
took it the same day (D-1218), and the KB and the READMEs on 2026-12-19 (`name_casing_scan.py --apply C`,
[name-casing inventory](../product/name-casing-inventory.md) §5). It changes text only: every identifier this record
renamed keeps its lower-case spelling (`owletly-core`, `OWLETLY_*`, `@owletly/*`, the module path, event subjects, the
file name `owletly PRD v2.docx`), and the logo wordmark waits on the founders' CF-16.
