---
# MADR 4.0 front matter. Copy this file to kb/adr/NNNN-short-kebab-title.md (next free number).
status: "proposed"          # proposed | accepted | rejected | deprecated | superseded by ADR-NNNN
date: YYYY-MM-DD            # date of the last status change (Asia/Dhaka calendar date)
decision-makers: []         # people/roles who own the decision, e.g. ["Platform architect", "Shield lead"]
consulted: []               # two-way communication (subject-matter experts)
informed: []                # one-way communication (teams that must know)
supersedes: []              # e.g. ["ADR-0004"]
superseded-by: ""           # filled in when a later ADR replaces this one
tags: []                    # e.g. [data, security, shield]
---

# ADR-NNNN: {Short title, representative of the solved problem and found solution}

## Context and Problem Statement

{Describe the context and problem statement in two to five sentences. Articulate the problem as a
question if useful. Link to the PRD section, contract clause, bug or incident that triggered it.}

## Decision Drivers

* {driver 1, e.g. a force, a facing concern, a quality attribute}
* {driver 2}
* …

## Considered Options

* {title of option 1}
* {title of option 2}
* {title of option 3}

## Decision Outcome

Chosen option: "{title of option 1}", because {justification, e.g. only option which meets
k.o. criterion decision driver | which resolves force X | … | comes out best (see below)}.

### Consequences

* Good, because {positive consequence, e.g. improvement of one or more desired qualities}
* Bad, because {negative consequence, e.g. compromising one or more desired qualities}
* Neutral, because {…}

### Confirmation

{How compliance with this ADR is confirmed: a test (name it), a linter/CI check, an architecture
fitness function, a code-review checklist item, a dashboard or alert. "We will be careful" is not
confirmation.}

## Pros and Cons of the Options

### {title of option 1}

{example | description | pointer to more information}

* Good, because {argument a}
* Good, because {argument b}
* Neutral, because {argument c}
* Bad, because {argument d}

### {title of option 2}

* Good, because …
* Bad, because …

## More Information

{Links to related ADRs, decision-log entries (D-NNN), bugs (BUG-NNNN), incidents (INC-NNNN),
external references, and the conditions under which this decision should be revisited.}

<!--
Lifecycle reminder (see kb/README.md §4):
  Proposed → Accepted (merged with this status) → optionally Deprecated or Superseded by ADR-NNNN.
  Once Accepted the body is immutable. To change a decision, write a new ADR that supersedes this one
  and edit ONLY the front-matter `status`/`superseded-by` fields of the old ADR.
  Every new ADR also gets a row in kb/decisions/decision-log.md and a line in kb/changelog.md.
-->
