---
status: "accepted"
date: 2026-11-17
decision-makers: ["Founders", "Platform architect"]
consulted: ["Ops lead", "All module leads"]
informed: ["All engineers and agents", "Support"]
tags: [process, knowledge-base, ops]
---

# ADR-0020: Knowledge base as code — `kb/` in the monorepo, rendered read-only in the ops console

## Context and Problem Statement

The founders require "a robust and updated knowledge base with all the ADRs, decisions, architecture
and a bug/incident log book". Owletly is built by parallel human and AI engineers; operators run it
module by module from the ops console (ADR-0014). Knowledge that lives outside the repository (wikis,
chat threads, slide decks — like PRD v1 as a .docx) drifts from the code and is invisible to agents and
to operators during an incident. Where does institutional memory live, how is it kept current, and how
do operators reach it?

## Decision Drivers

* Docs must change in the same pull request as the behaviour they describe (contract §12: "Whoever
  changes behaviour updates the KB in the same change").
* Readable by humans (GitHub/IDE/ops console) and by agents (plain Markdown, predictable paths).
* Available to operators during incidents, next to the controls.
* Durable history (Git), reviewable diffs, no vendor lock-in.
* Diagrams that can be diffed (text-based).

## Considered Options

* **`kb/` directory of Markdown in the monorepo** (ADRs, decision log, architecture, logbook, runbooks, changelog), Mermaid diagrams, served read-only by `GET /ops/v1/kb` from `OWLETLY_KB_DIR`
* External wiki (Notion/Confluence) linked from the repo
* Docs site generator (Docusaurus/MkDocs) published separately
* Code comments + README per package only

## Decision Outcome

Chosen option: **KB as code in `kb/`, rendered read-only in the ops console**, because it is the only
option where the knowledge is versioned with, reviewed with, and shipped with the system it describes,
and is visible to operators at the point of action.

Structure (index and conventions in `kb/README.md`):
`product/` (PRD and product docs), `brand/` (brand evaluation and guidelines), `architecture/`
(binding contract, C4 overview, fraud-scoring spec, security, AI, data model, event catalog,
`modules/<id>.md`), `adr/` (MADR, ADR-0001), `decisions/decision-log.md`, `logbook/bugs.md`,
`logbook/incidents/INC-NNNN-*.md`, `runbooks/`, `changelog.md`.

Serving: the ops module exposes `GET /ops/v1/kb` (tree) and `GET /ops/v1/kb/*path` (raw Markdown) from
`OWLETLY_KB_DIR`, **read-only**, platform admins only, with path-traversal protection (clean the path,
reject `..`, resolve symlinks and require the result to stay under `OWLETLY_KB_DIR`, only `.md` and image
files). `apps/ops` renders Markdown and Mermaid client-side. The container image includes `kb/`.
Editing happens only through Git.

### Consequences

* Good, because docs and code evolve atomically and are reviewed together.
* Good, because operators see runbooks and ADRs next to the kill switches during incidents.
* Good, because agents can read and update the KB with ordinary file tools.
* Bad, because non-engineers (founders, support) need Git or the ops console to contribute; a
  "suggest edit" flow may be added later.
* Bad, because Markdown rendering differences (Mermaid versions) between GitHub and the ops console;
  diagrams should stick to widely supported Mermaid syntax (flowchart, sequenceDiagram, stateDiagram-v2).
* Neutral, because the KB contains no secrets or customer data (review rule) — it is shipped in images.

### Confirmation

* PR checklist: behaviour change ⇒ KB updated (module doc, event catalog, runbook, changelog, bug entry).
* Ops tests: `GET /ops/v1/kb/../../etc/passwd` and symlink escapes return 400/404; non-admin → 403.
* Planned `scripts/kb-lint` (CI): broken relative links, ADR front matter, ADR index completeness,
  BUG/INC numbering monotonic and unique, event types in manifests ⊆ event catalog.
* Secret scanning (gitleaks or equivalent) covers `kb/`.

## Pros and Cons of the Options

### KB as code + ops rendering

* Good, because versioned, reviewable, agent-friendly, operator-visible.
* Bad, because contribution barrier for non-engineers.

### External wiki

* Good, because easy editing for everyone.
* Bad, because drifts from code; invisible to agents and offline/air-gapped operators; access sprawl.

### Separate docs site

* Good, because nice navigation/search.
* Bad, because another pipeline; still needs the in-repo source (can be added later on top of `kb/`).

### Code comments only

* Bad, because no home for cross-cutting decisions, incidents, runbooks.

## More Information

* Contract §11 (`GET kb`, `GET kb/*path`), §12 (KB rules). Index: `kb/README.md`.
* Decision log: D-021.
