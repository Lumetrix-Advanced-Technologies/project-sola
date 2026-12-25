# pilot — owlKEEPER · Autopilot (the owner-controlled autopilot)

> Status: Living · Owner: owlKEEPER team · Created 2026-12-25 · Last reviewed 2026-12-25 (tasks C1 and C2: the action
> catalogue, the agent principal, the in-process executor)
> Manifest: `services/core/internal/modules/pilot/module.go` · Version: 0.1.0 · Tier: suite
> Decisions: D-1681 (decision 5 of the beta plan: no extra token per action, the approvals inbox on every plan, `act` on
> ERP and above, two steps for money out above Tk 5,000, every policy off and seven dry-run days before `act`; "AI
> proposes, core disposes"), D-587 (Owletly never holds buyer money), D-746 (no platform data for AI training) ·
> [ADR-0030](../../adr/0030-agent-runtime-and-owner-policies.md) · ADR-0026 §7 ("owner as proxy")
> Code: `services/core/internal/modules/pilot` · port consumed: `AgentPrincipals` (identity) · Runbook: the autopilot's
> runbook comes with task C8 (`kb/runbooks/autopilot.md`)

## 1. Purpose

The suite runs parts of the business for the owner — confirming orders, holding risky ones, booking couriers, sending
draft purchase orders, publishing approved listings, replying in chat, recording refunds — **only** in the ways the
owner allows and **only** through the commands a person uses. The public beta's track C builds it in steps: the action
catalogue and the agent principal (C1, C2, this release), owner policies (C3), the runtime that turns events into
proposals (C4), approvals on the console and the owner's phone (C5), dry run and the daily digest (C6), the safety stops
(C7), the documents (C8), the live gates (C9) and the plan gate (C10). The flag `pilot.enabled` is **off at launch**.

The rule is "AI proposes, core disposes" (D-1681, ai.md rule 1): a proposal names a catalogue action and its input,
nothing else. pilot never writes another module's schema and never calls a provider: every change is **one call of the
owning module's REST route**, made in process through the app's own router as the workspace's **agent principal**, so
the module guard, the kill switches, RBAC, the branch scope, validation, idempotency and the module's own audit apply
exactly as for a person.

## 2. Manifest summary

| Field | Value |
|---|---|
| ID / Product / Name | `pilot` / `keeper` / `owlKEEPER · Autopilot` |
| Colour | `#239588` (owlKEEPER teal) |
| DependsOn | `identity` (the agent principal through `AgentPrincipals`, resolved at call time). The catalogue's commands belong to closer, sales, shield, stock and connect, reached only through their REST routes |
| Permissions | `pilot.read` (the catalogue, the agent principal; later proposals and approvals), `pilot.policy.manage` (switch actions on and off, set limits: task C3), `pilot.approve` (approve or reject proposals, with the action's own permission: C5), `pilot.stop` (stop everything at once: C7). Owners and admins hold them all; every role reads |
| Settings | None yet |
| Flags | `pilot.enabled` — run the autopilot for this workspace — default **off** (D-1681) |
| Actions | None yet |
| Publishes / Consumes | None yet (the runtime's subscriptions are task C4) |
| Integrations | None: pilot calls core's own routes only |

## 3. The action catalogue (task C1)

`pilot/catalogue.go` is the closed list of what the autopilot may ever do; a new action is a reviewed code change, never
data. Each entry names the owning module, the REST method and path (`{name}` filled from the input field of that name,
url-escaped; the other input fields are the JSON body), the permission the route requires, a JSON Schema of the input
(`additionalProperties: false`, so a proposal cannot smuggle a field into the command), `money_out` with its amount
source, whether a person can undo it and how, the default mode (`off` for every action) and the metered action the
**command itself** may charge (D-1681: the autopilot adds no token of its own). `GET /v1/pilot/actions` lists it.

| Code | Command | Permission | Money out | Reversible | Token the command may charge |
|---|---|---|---|---|---|
| `closer.conversation.reply` | `POST /v1/closer/conversations/{conversation_id}/messages` (text, `keep_autopilot`) | `closer.conversation.manage` | no | no | — |
| `sales.order.confirm` | `POST /v1/sales/orders/{order_id}/confirm` | `sales.order.manage` | no | yes (cancel) | `shield_full_check` |
| `shield.order.hold` | `POST /v1/shield/orders/{order_id}/override` (`voice_confirm` or `advance_fee` only, with a reason) | `shield.override` | no | yes (override `auto_approve`) | `confirmation_call` |
| `shield.courier.book` | `POST /v1/shield/shipments` | `shield.dispatch.manage` | no | yes (cancel the booking) | — |
| `stock.purchase_order.send` | `POST /v1/stock/purchase-orders/{po_id}/send` | `stock.purchase.manage` | **yes** (the order's total, from the proposal) | yes (cancel) | — |
| `connect.listing_draft.publish` | `POST /v1/connect/listing-drafts/{draft_id}/publish` (approved drafts only) | `connect.manage` | no | yes (pause the listing) | — |
| `shield.advance.record_refund` | `POST /v1/shield/advance-payments/{advance_id}/record-refund` (amount required) | `shield.override` | **yes** (`amount_minor`) | no | — |

Sending a purchase order commits the merchant's money to a supplier (Owletly never pays one, NEW-32), so it counts as
money out and the two-step rule (task C7) weighs it at the order's total. Recording a refund moves no money itself: the
merchant refunded from their own account (D-587). Static rules (`Action.check`, at start-up) and
`TestCatalogueResolvesToRoutesAndPermissions` keep every entry a write route of its own module that the registered
modules serve, with a permission that module declares, never owner-only and never a `pilot.*` one.

## 4. The agent principal (task C2)

The autopilot acts as one **agent principal** per workspace, provided by identity (`contracts.AgentPrincipals`,
identity.md §9): a row of `identity.api_keys` named `pilot@<workspace slug>` with `agent = 'pilot'`, **no usable secret**
(it never authenticates a request), **no role** (so never the owner wildcard) and **exactly** the permissions of the
enabled actions in `agent_permissions`. Owner-only rights (`identity.owner.*`, `billing.manage`) are refused and dropped.

- **Sync.** Whenever an action is switched on or off (task C3's policies), pilot syncs the principal to
  `PermissionsFor(enabled actions)` on behalf of the **person** who changed it: an API key or the agent itself can never
  sync it, and identity refuses a permission that person does not hold. That person becomes the principal's **giver**
  (`created_by`; the last person to sync it counts). No enabled action and no principal: none is made.
- **Resolve on every action.** The executor resolves the principal before each call: its permissions narrowed to its
  giver's current access, and its **branches** its giver's current ones (B2: a branch manager's autopilot is refused
  with `branch_forbidden` outside that manager's branches; an owner's or admin's reaches every branch). A giver who
  left or was disabled stops it (`agent_creator_lost_access`) until a current owner or admin switches an action on
  again, which makes that person the giver of the same principal; it is refused once revoked (`agent_revoked`).
- **Listed and revocable.** It shows on the console's API keys page (kind `agent`, "Autopilot", its permissions);
  revoking it there stops the autopilot at once. A revoked principal is never revived: the next sync creates a new one
  with a new id.
- **Audit.** Its REST principal carries `Agent = "pilot"`, so every audit row the call writes has actor type `agent`
  (`audit.ActorAgent`, platform migrations 0006 and 0007), the principal's id (`agent:<id>`) and request id
  `pilot:<proposal id>`. That prefix is reserved: `httpx.RequestIDMiddleware` honours it only on the autopilot's own
  in-process call and gives any other request carrying it a fresh id, so the link to a proposal cannot be forged. The
  idempotency and rate-limit subject is the agent (`agent:pilot`), not the principal's id, so a retry under the same
  proposal replays even after a revoke and re-sync. The ops audit page filters by actor type
  (`GET /ops/v1/audit?actor_type=agent`).

## 5. The executor

`execute(ctx, tenant, {proposal_id, action, input})` (`execute.go`; the runtime of C4 and the approvals of C5 call it):

1. refuses before any call, audited as `pilot.action.refused` (actor `system:pilot`): an unknown action
   (`unknown_action`), input outside the schema, pilot killed, the flag off (`pilot_disabled`), the action not switched
   on by its own policy (`action_not_enabled`: the gate C3's policies provide, modes `approve` and `act`; until then
   none is, so every action is refused — a permission alone never decides, since `shield.override` covers both the hold
   and the money-out record refund), no principal (`agent_not_set_up`) or a revoked one;
2. builds the request: a fresh chi routing context, the agent principal in the context, `X-Request-ID` and
   `Idempotency-Key` both `pilot:<proposal id>` (a retry replays the first answer instead of acting twice; a proposal's
   execution is final, a refused one included, so a new attempt is a new proposal; the stored answer lasts 24 hours,
   so C4 persists the outcome on the proposal and never executes a proposal that has one, ADR-0030);
3. serves it through the app's finished router (`RootRoutes` hands pilot the router; pilot mounts nothing outside
   `/v1`) and records the outcome — status, problem code, the permission a 403 named, whether it was replayed —
   as `pilot.action.executed` with actor the agent principal. Never the input: it may hold customer data.

There is deliberately **no route that executes an action**: the autopilot acts on its own proposals and their approvals.

## 6. API

| Route | Permission | Answer |
|---|---|---|
| `GET /v1/pilot/actions` | `pilot.read` | `data`: every catalogue entry with `caller_allowed` (the caller holds its permission: who may switch it on or approve it) and `agent_allowed` (its policy switches it on and the active principal holds its permission); `agent`: as below |
| `GET /v1/pilot/agent` | `pilot.read` | `principal` (null until the first action is enabled; never a secret), `active`, `principal.branch_ids` (its giver's branches; null = every branch), `actions` (the catalogue codes switched on and covered by its permissions), `enabled` (the flag) |

## 7. Data

Schema `pilot` (migration 0001) has no table yet: the catalogue is code and the principal is identity's. The owner
policies, proposals and approvals of tasks C3 to C5 are its first tables, each with forced RLS
([data-model.md](../data-model.md) §4.20).

## 8. Operating notes

- **Stop it now:** switch `pilot.enabled` off for the workspace (ops → module flags), or revoke `pilot@<workspace>` on
  the console's API keys page; the one-tap stop is task C7.
- **Who did this?** Filter the ops audit page by actor type `agent`; the request id `pilot:<proposal id>` names the
  proposal behind every row.

## 9. Tests

`catalogue_test.go` (the launch catalogue, permissions per enabled set, requests built only from the schema),
`agent_integration_test.go` (every entry resolves to a registered route and permission; each of the seven actions is
refused with `permission_denied` naming its permission while the principal lacks it, and runs through its real command
once it holds exactly that permission — confirm, hold, send the purchase order, book the courier and reply succeed;
publishing and recording a refund get exactly the owner's answer; the audit rows carry actor `agent:<id>` and the
proposal id; a retry is replayed, also under a new principal after a revoke; nothing runs unless its policy switches it
on, so a principal holding `shield.override` for the hold cannot record a refund; a revoked principal and the flag off
do nothing; a branch manager's autopilot stays in that manager's branches and a disabled giver's is recovered by an
owner's re-sync; the routes), identity's `agents_integration_test.go` (the principal, its giver and branches), httpx's
`principal_agent_unit_test.go` (the reserved request id) and ops' `audit_actor_type_integration_test.go` (the
filter).
