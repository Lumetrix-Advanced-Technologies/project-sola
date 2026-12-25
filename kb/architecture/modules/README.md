# Module documentation

> Status: **Living** · Owner: Architecture (template) · each module team (its own `<id>.md`) · Created 2026-11-18
> Binding rules: [contract](../00-architecture-contract.md) §4 (module system), §5 (data), §6 (events), §7 (ports).

Every module has **one document** in this directory, `kb/architecture/modules/<id>.md`, written by the team that
builds it, in the **same pull request** as the code (README §5, contract §12). The ops console renders settings,
flags, actions and health from the manifest, so this document does not repeat them field by field; it explains
what they *mean*, how the module works and how to operate it.

| Module | Doc | Brand product (manifest `Product`) | Tier | Depends on |
|---|---|---|---|---|
| `identity` | `identity.md` | Owletly, the parent (`owletly`) | platform | — |
| `ops` | `ops.md` | Owletly, the parent (`owletly`) | platform | identity |
| `payments` | `payments.md` | Owletly, the parent (`owletly`) | core | identity |
| `billing` | `billing.md` | Owletly, the parent (`owletly`) | platform | identity |
| `notify` | `notify.md` | Owletly, the parent (`owletly`) | platform | identity |
| `books` | `books.md` | owlERP (`erp`) | core | identity |
| `stock` | `stock.md` | owlERP (`erp`) | core | identity |
| `crm` | `crm.md` | owlKEEPER (`keeper`) | core | identity |
| `sales` | `sales.md` | owlKEEPER (`keeper`) | core | stock, books, crm |
| `checkout` | `checkout.md` | owlKEEPER (`keeper`) | suite | sales |
| `closer` | `closer.md` | owlKEEPER (`keeper`) | suite | crm, stock, sales, checkout |
| `shield` | `shield.md` | owlERP (`erp`) | suite | sales, crm |
| `live` | `live.md` | owlLIVE (`live`) | suite | stock, sales, checkout, closer |
| `pulse` | `pulse.md` | owlERP (`erp`) | suite | sales, books |
| `try` | `try.md` | owlXR (`xr`) | extension | stock |
| `play` | `play.md` | owlKEEPER (`keeper`) | extension | crm |
| `edu` | `edu.md` | owlEDU (`edu`) | suite | identity |
| `connect` | `connect.md` | Owletly, the parent (`owletly`): Owletly connect, *Apps & channels* | suite | identity, stock, sales, books (seed order; ports resolved lazily; also crm and checkout through contracts) |
| `pos` | `pos.md` | owlERP (`erp`): owlERP POS, the counter | suite | identity, stock, sales, books, crm (every port resolved at call time; public beta track B3, [ADR-0029](../../adr/0029-branches-branch-scoped-roles-and-pos.md)) |
| `pilot` | `pilot.md` | owlKEEPER (`keeper`): the owner-controlled autopilot | suite | identity (the agent principal through `AgentPrincipals`, resolved at call time; every action calls its module's REST route in process; the owner policies read billing's `ProductTiers` for `act` and stock's `Branches`, both optional; the runtime's rules read sales' `Orders` and consume four source events; the live gates read notify's `SMSReach`; public beta track C1-C10, runbook [autopilot](../../runbooks/autopilot.md), [ADR-0030](../../adr/0030-agent-runtime-and-owner-policies.md)) |

*(Every registered module has its document in this directory ([contract](../00-architecture-contract.md) §12): a module
without one fails `services/core/internal/modules/all/kb_docs_test.go`, so a new module brings its `<id>.md` in the
same change. Dependencies are the contract stub `DependsOn`
lists — [overview.md §4](../overview.md). Brand products follow the [contract](../00-architecture-contract.md) §1 map. The table, each
document's title and its "ID / Product / Name" row are checked against the manifests by
`services/core/internal/modules/all/kb_docs_test.go`.)*

## Rules

1. File name = module id: `modules/books.md`. One file per module; split a very large module into
   `modules/<id>/…` only with an index at `modules/<id>.md`.
2. Keep it **true**. A pull request that changes behaviour, a table, an event, a setting, a flag, an action or an
   endpoint updates this document (and the data model and event catalog) in the same PR.
3. Replace every `<…>` in the template. If a section does not apply, write "None" and why — never delete the heading.
4. Link instead of copying: the KB has one place for each fact (data model → [`../data-model.md`](../data-model.md), event payloads →
   [`../event-catalog.md`](../event-catalog.md), decisions → [`../../adr/`](../../adr/)).
5. Write for the engineer on call at 02:00: exact commands, exact setting keys, exact table names.

## Template

Copy everything below the line into `modules/<id>.md`.

---

```markdown
# <module id> — <product name> module

> Status: Living · Owner: <team> · Created YYYY-MM-DD · Last reviewed YYYY-MM-DD
> Manifest: `services/core/internal/modules/<id>/module.go` · Version: <semver> · Tier: <platform|core|suite|extension>

## 1. Purpose

<Two to four sentences. Which merchant problem does this module solve? What is explicitly out of scope?>

## 2. Manifest summary

| Field | Value |
|---|---|
| ID / Product / Name | `<id>` / `<product>` / `<display>` |
| Colour | `<#hex>` |
| DependsOn | <ids> (and why each) |
| Permissions | `<module>.<resource>.<action>`, … with the role(s) that hold them |
| Settings | <key — meaning — default> (full schema in the manifest; tenant-tunable in ops) |
| Flags | `<module>.<flag>` — meaning — default |
| Actions | `<key>` — what it does — dangerous? — scope tenant/global |
| Publishes | event types (→ [event catalog](../event-catalog.md) §3.x) |
| Consumes | event types and the handler names `<module>__<handler>` |
| Integrations | `<kind>.<provider>` |
| Metrics | names exported for ops |

## 3. Domain model

<Aggregates, invariants, state machines (mermaid `stateDiagram-v2`). The rules that must always hold, stated as
checkable invariants, and the test that checks each.>

## 4. Data

| Table | Purpose | Notes (RLS enrolled? unique keys, volume) |
|---|---|---|
| `<schema>.<table>` | | |

Migrations: `migrations/NNNN_….sql` — <what each does>. Conventions followed: [data-model §3](../data-model.md).
Retention and volume: <numbers, partitioning plan>.

## 5. API

| Method and path | Permission | Idempotent (`Idempotency-Key`)? | Purpose |
|---|---|---|---|
| `GET /v1/<id>/…` | `<perm>` | n/a | |

Public routes (`/public/v1/<id>`), hooks (`/hooks/<id>`) and who verifies what: <…>.
Error codes introduced (`problem+json` `code`): <…>.

## 6. Ports and integrations

| Port / integration | Direction | Notes |
|---|---|---|
| `contracts.<Port>` | provides / consumes | resolved eagerly (declared dependency) or lazily |
| `<kind>.<provider>` | | simulator behaviour and live adapter notes |

## 7. Events

Published and consumed events with a one-line meaning; the **payload is documented only in the event catalog**.
Idempotency keys used by consumers: <…>. Ordering assumptions: <…>.

## 8. Settings, flags and actions

| Key | Kind | Default | Effect | Safe range / danger |
|---|---|---|---|---|

## 9. Operations (runbook)

| Question | Answer |
|---|---|
| How do I know it is healthy? | `Health()` details, metrics, dashboards, alerts |
| What are the usual failure modes? | symptom → cause → fix |
| What does the kill switch do here? | which routes/consumers/jobs stop; what keeps persisting (D-059) |
| How do I replay or repair? | commands/actions; idempotency guarantees |
| Which jobs run? | kinds, schedules, retry policy (→ [jobs runbook](../../runbooks/jobs.md)) |
| What can wake someone up? | alert → severity (→ [incident matrix](../../logbook/incidents/README.md)) |

## 10. Security and privacy

<PII handled and where it lives; RLS enrolment; secrets; abuse cases and rate limits; links to the module's rows in
the [STRIDE tables](../security.md).>

## 11. Testing

<Unit tests (domain logic), integration tests (`testkit.NewDB`), property tests, test vectors, simulators used.
How to run: `go test -p 2 ./internal/modules/<id>/...`>

## 12. Known limitations and open questions

| Limitation / question | Impact | Owner | Tracking (BUG-NNNN / issue / ADR) |
|---|---|---|---|

## 13. Change history

| Date | Change | PR / ADR |
|---|---|---|
```
