---
status: "accepted"
date: 2026-11-17
decision-makers: ["Platform architect"]
consulted: ["Founders", "All module leads"]
informed: ["All engineers and agents working in the monorepo"]
tags: [process, knowledge-base]
---

# ADR-0001: Record architecture decisions as MADR 4 documents in `kb/adr/`

## Context and Problem Statement

Owletly is being built by several engineers (human and AI agents) in parallel, against a binding
architecture contract (`kb/architecture/00-architecture-contract.md`). The PRD v1 mixed product
requirements, architecture and implementation detail in one Word document, with no record of *why*
choices were made (e.g. why Asynq, why a separate vector DB, why that fraud formula). When the PRD
was evaluated we found ten specification defects (BUG-0001…BUG-0010) whose root cause was largely
undocumented, unreviewed decisions. How do we record significant decisions so that they are
discoverable, reviewable, durable and cheap to write?

## Decision Drivers

* Parallel teams need one authoritative place to learn what was decided and why.
* Decisions must be reviewable in the same pull request as the code that implements them.
* Format must be lightweight enough that people actually write ADRs (target: < 1 hour each).
* History must be immutable: a reader must be able to see what we believed at a point in time.
* AI agents read the KB; structure must be predictable and machine-parsable.

## Considered Options

* MADR 4 (Markdown Architectural Decision Records) in `kb/adr/`, numbered, immutable once accepted
* Nygard-style minimal ADRs (Context / Decision / Status / Consequences)
* Wiki / Notion / Confluence pages outside the repo
* No ADRs — rely on the architecture contract and code comments

## Decision Outcome

Chosen option: **MADR 4 in `kb/adr/`**, because it is the only option that is versioned with the
code, reviewable in PRs, explicit about *considered options and trade-offs* (which PRD v1 lacked),
and has a defined "Confirmation" section that forces us to state how compliance is checked.

Rules:

1. Files are `kb/adr/NNNN-kebab-title.md`, numbered sequentially from `0001`; numbers are never reused.
   `0000-template.md` is the template.
2. Lifecycle: **Proposed → Accepted → (Deprecated | Superseded by ADR-NNNN)**; `Rejected` is a valid
   terminal state for proposals we decided against (we keep them — they record why not).
3. An Accepted ADR's body is immutable. Changing a decision = new ADR that supersedes the old one;
   only the old ADR's front-matter `status` / `superseded-by` fields are edited.
4. Changes to `00-architecture-contract.md` require an ADR (contract header rule) and a row in
   `kb/decisions/decision-log.md`. Smaller decisions that do not merit an ADR go only in the
   decision log.
5. Every ADR must fill in **Confirmation** with a concrete mechanism (test, lint, CI check, review
   checklist item, dashboard/alert).

### Consequences

* Good, because decisions are searchable (`grep -r "status: \"accepted\"" kb/adr`) and travel with the code.
* Good, because the "Considered Options" section makes reviewers argue with alternatives, not opinions.
* Good, because the ops console renders `kb/` read-only (ADR-0020), so operators see the same truth.
* Bad, because writing an ADR adds friction to a change; mitigated by the decision log for small items.
* Bad, because immutability means some ADRs will be outdated; the `superseded-by` link mitigates it.

### Confirmation

* PR review checklist item: "Does this change alter a contract clause or make a significant
  decision? → ADR + decision-log row present."
* `kb/README.md` ADR index must list every file in `kb/adr/` (reviewed when adding an ADR; a future
  CI script `scripts/kb-lint` will compare the index against the directory and check front matter).
* Ops console `GET /ops/v1/kb` lists ADRs; a missing ADR is visible to operators.

## Pros and Cons of the Options

### MADR 4 in `kb/adr/`

* Good, because explicit sections for drivers, options, pros/cons and confirmation.
* Good, because YAML front matter is machine-readable (status, date, decision-makers).
* Neutral, because slightly longer than Nygard format.
* Bad, because authors must learn the template (one page).

### Nygard-style minimal ADRs

* Good, because shortest possible format.
* Bad, because no structured place for rejected alternatives — exactly what PRD v1 was missing.
* Bad, because no confirmation section; decisions silently rot.

### Wiki / Notion / Confluence

* Good, because rich editing and comments for non-engineers.
* Bad, because not versioned with code; drifts; not visible to agents working in the repo.
* Bad, because access control and vendor lock-in.

### No ADRs

* Good, because zero overhead.
* Bad, because the contract would accumulate unexplained rules; new engineers could not tell which
  rules are load-bearing.

## More Information

* MADR: <https://adr.github.io/madr/> (version 4.0.0 template).
* Decision log: `kb/decisions/decision-log.md` (D-001).
* KB conventions: `kb/README.md`.
