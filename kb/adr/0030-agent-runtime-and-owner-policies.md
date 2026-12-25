---
status: "proposed"
date: 2026-12-25
decision-makers: ["Platform architect", "owlKEEPER lead"]
consulted: ["Product (decision 5 of the beta plan, D-1681)", "Security reviewer", "Billing lead"]
informed: ["All engineers", "Support"]
supersedes: []
superseded-by: ""
tags: [autopilot, agent, rbac, audit, catalogue, policies, public-beta]
---

# ADR-0030: Agent runtime and owner policies

> **Proposed 2026-12-25** with the public beta's track C. Sections 1 to 3 (the actor type, the catalogue and the agent
> principal) are built (tasks C1 and C2) and fixed by this record; sections 4 to 7 record the rules D-1681 already set
> for the tasks still to come (C3 to C10) and are completed, with their confirmation, as those tasks land (task C8
> writes the final text and asks for acceptance). It adds the 20th module, `pilot`.

## Context and Problem Statement

ADR-0026 §7 lets the suite run the business for the owner ("owner as proxy") within the owner's policies, approvals on
the owner's phone, a dry run and a kill switch. Until the beta, two bespoke approval queues existed (MCP orders above the
owner's amount, the last unit of a marketplace listing) and the AI service could only classify and phrase (ADR-0011
rule 4). How does an autopilot change things in a workspace without a second write path around the modules, without
ever holding more rights than the owner gave it, and so that every change says, in the audit log, that the autopilot
made it and why?

## Decision Drivers

* "AI proposes, core disposes" (D-1681, ai.md rule 1, security.md §8.1 L2): the AI never writes; core's own commands do.
* Contract §4: no module writes another's schema; cross-module changes go through ports or the owning module's API.
* Least privilege: an agent holds exactly what its enabled actions need, never the owner wildcard or an owner-only right.
* Revocable and attributable: the owner can see and revoke the agent like any key; every audit row names it.
* D-587: Owletly never holds or sends buyer money; the agent initiates no payment outside an existing command.
* D-1681: every policy ships off, seven dry-run days before `act`, two steps for money out above Tk 5,000, no extra
  token per action, the approvals inbox on every plan and `act` on ERP and above.

## Considered Options

* A. A closed action catalogue executed through the in-process REST router as a per-workspace agent principal (chosen)
* B. Each action as a port method the owning module provides for the autopilot
* C. The autopilot as a system actor with direct service calls (like the modules' jobs)
* D. Owner-scoped OAuth grants: the autopilot as an MCP client of the owner's own workspace

## Decision Outcome

Chosen option: **A**, because it reuses every guard a person meets without a single new write path, and the agent's
rights are an ordinary, visible, revocable identity row.

### 1. Actor type `agent`

`audit.ActorAgent = "agent"` joins user, api_key, system and platform_admin (platform migration 0006 widens
`platform.audit_log.actor_type` with a `NOT VALID` CHECK, and 0007 validates it in its own transaction, so no scan
blocks audited writes). `httpx.Principal.Agent` names the agent of an agent principal; its audit actor is
`agent:<principal id>`, and its idempotency and rate-limit subject is the agent, `agent:pilot`, within the workspace,
so it stays the same when a revoked principal is replaced by a new one. Every call the agent makes carries the request
id `pilot:<proposal id>`, so every row any module writes for it names the proposal. The prefix is reserved:
`httpx.RequestIDMiddleware` honours a `pilot:` request id only on a request that already carries the autopilot's
principal (its in-process call), and gives any other request a fresh id, so no person or key can write rows that look
like a proposal's. The ops audit page filters by actor type.

### 2. The action catalogue

`pilot/catalogue.go` is the only way the autopilot changes anything: code, reviewed, never data. An entry is one write
route of its own module (method, path, the permission the route requires), a closed JSON Schema of its input, whether
money leaves the merchant (`money_out`, with where its amount comes from), whether a person can undo it, its default
mode (`off`) and the metered action the command itself may charge (`token_code`; the autopilot adds none, D-1681). The
launch catalogue is the seven commands that already exist: reply in chat, confirm an order, hold an order through
shield's review, book a courier, send a draft purchase order (money out: it commits the merchant's money to a
supplier), publish an approved listing draft, record a refund (money out; it records a refund the merchant made, D-587).
A port call is possible for a later action that has no route; none of the launch actions needs one.

### 3. The agent principal and the executor

identity provides `contracts.AgentPrincipals`: per workspace and agent, one row of `identity.api_keys` (`agent`,
`agent_permissions`) named `pilot@<workspace>`, with no usable secret, no role and exactly the permissions of the enabled
actions; owner-only rights are refused; a sync is made on behalf of a person and never grants what that person lacks.
That person becomes its **giver** (`created_by`, rewritten by every sync made by a person, so the last giver counts): a
principal whose earlier giver left works again once a current owner or admin syncs it, and an action a later owner
switches on is not cut back to the first giver's role. Resolution narrows it to its giver's current permissions **and
branches** (B2: a branch manager's autopilot works in that manager's branches only, `branch_forbidden` elsewhere),
refuses it when the giver lost access and refuses it once revoked; it is listed and revocable on the console's API keys
page, and a revoked one is never revived. The executor turns one proposal into one in-process request through the
app's finished router, as that principal, with `Idempotency-Key: pilot:<proposal id>`, and records the outcome (never
the input) as `pilot.action.executed`. There is no route that executes an action.

A permission can cover more than one action (`shield.override` covers both the hold and the money-out
`record_refund`), so the principal's permissions never decide on their own what runs. The executor also asks the owner
policies (§4) whether the action itself is switched on for execution, through a gate that C3 provides; until then
nothing is switched on and every action is refused with 403 `action_not_enabled` (fail closed). `GET /v1/pilot/agent`
and `agent_allowed` in `GET /v1/pilot/actions` list only actions that are both switched on and covered.

### 4. Modes and owner policies (task C3)

Per action (and later per branch): `off`, `dry_run`, `suggest`, `approve`, `act`, with limits per action amount and per
day (count and amount) and quiet hours (notify's helper). Every policy ships `off`. A policy change syncs the agent
principal (§3), with the person who changed it as its giver. **Binding for C3:** the policies provide the executor's
gate (`service.enabled`): the actions whose mode executes, `approve` or `act`; `off`, `dry_run` and `suggest` never
execute, whatever permission the principal holds. Hard rule in code: a money-out action is never `act` above the
two-step threshold (Tk 5,000 or the catalogue currency's equivalent).

### 5. Dry run before `act` (task C6)

`dry_run` records what the autopilot would have done (act, approve, suggest or refused) without executing. Switching an
action from `dry_run` to `act` needs seven dry-run days or an explicit owner override written to the audit log (D-1681).

### 6. Money out and approvals (tasks C5 and C7)

Above the threshold a money-out approval needs a session with two-step login, and with two owners or admins a different
approver; approvals reach the owner in the console and by email and SMS with a signed, single-use, expiring link.

### 7. Metering (task C10)

No token per autopilot action (D-1681): the commands keep their own channel costs (ADR-0027 §2); the approvals inbox is
on every plan and `act` mode on the ERP tier and above.

### Consequences

* Good, because every guard a person meets applies to the agent with no new write path, and the catalogue is the whole
  attack surface a prompt injection can reach (the red-team gate of task C7 tests exactly it).
* Good, because the agent's rights are visible and revocable where owners already manage keys, and every audit row says
  "agent" and names the proposal.
* Bad, because an in-process REST call costs a request's middleware per action (acceptable at the autopilot's volume).
* Bad, because a proposal's execution is final under its idempotency key: a call refused (4xx) is replayed for 24 hours,
  so the runtime makes a new proposal instead of retrying a refused one.
* Binding for C4: the idempotency store keeps a response for 24 hours only, so it is not what makes an action run at
  most once. The runtime persists every outcome on its proposal (`pilot.proposals`) and never executes a proposal
  that has one; a retry is allowed only for a proposal whose execution did not answer (a crash before the outcome was
  stored), and then only under the same proposal id, which the agent-wide subject (§1) replays even across a revoke
  and re-sync.
* Neutral, because an agent principal is an `identity.api_keys` row: the key list, revocation, `revoke_all_api_keys` and
  the API-key event already cover it.

### Confirmation

Tasks C1 and C2: `pilot/catalogue_test.go`, `pilot/agent_integration_test.go` (`TestCatalogueResolvesToRoutesAndPermissions`,
`TestCatalogueActionsRunAsTheAgent`, `TestActionsAndAgentRoutes`, `TestAgentStaysInItsGiversBranches`),
`identity/agents_integration_test.go` (`TestAgentPrincipals`, `TestAgentPrincipalFollowsItsGiver`),
`ops/audit_actor_type_integration_test.go`, `httpx/principal_agent_unit_test.go` (`TestReservedAgentRequestID` too) and
`kb_contract_test.go` (the 20 modules). Tasks C3 to C9 add theirs.

## Pros and Cons of the Options

### A. Catalogue through the in-process router as an agent principal (chosen)

* Good: one write path per command (the person's), with RBAC, kill switches, the branch scope, validation, idempotency
  and audit as they are; nothing to keep in sync.
* Bad: the request and its JSON are rebuilt in process (connect's MCP tools already do this, ADR-0025 §6).

### B. A port per action

* Good: typed calls, no HTTP layer.
* Bad: every module grows a second entry point that must repeat its route's guards; a missed check is a privilege hole.

### C. A system actor with direct service calls

* Bad: a system actor holds every right, the audit shows "system", and the owner cannot see or revoke it.

### D. The autopilot as an OAuth client of the workspace

* Bad: the grant is a person's (narrowed to them, revoked with them), carries MCP scopes rather than exact permissions,
  and puts a network hop and token handling in the path of every action.

## More Information

Module doc: [modules/pilot.md](../architecture/modules/pilot.md); identity's agent principals: identity.md §9; the
autopilot's plan: [beta plan](../product/beta-plan.md) track C; ADR-0026 §7 (owner as proxy), ADR-0011 rule 4, ADR-0027 §2.
