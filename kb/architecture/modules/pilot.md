# pilot — owlKEEPER · Autopilot (the owner-controlled autopilot)

> Status: Living · Owner: owlKEEPER team · Created 2026-12-25 · Last reviewed 2026-12-25 (tasks C1 and C2: the action
> catalogue, the agent principal, the in-process executor; task C3: the owner policies; task C4: the runtime; task C5:
> the approvals inbox and the phone path; task C6: the dry run's shadow log and the daily digest; task C7: the safety
> stops, the anomaly stop, the execution rate, the maker and checker of money out and the actions red team; tasks C8 to
> C10: the documents and the console's help, the live gates, the metering and plan, the order rules weighing the order
> as sales holds it; the C9 review: the reorder rule weighing its purchase order as stock holds it, the SMS gate
> reading suppressions, the act tiers held by billing's validation, the global flag read by the gate itself)
> Manifest: `services/core/internal/modules/pilot/module.go` · Version: 0.4.0 · Tier: suite
> Decisions: D-1681 (decision 5 of the beta plan: no extra token per action, the approvals inbox on every plan, `act` on
> ERP and above, two steps for money out above Tk 5,000, every policy off and seven dry-run days before `act`; "AI
> proposes, core disposes"), D-587 (Owletly never holds buyer money), D-746 (no platform data for AI training) ·
> [ADR-0030](../../adr/0030-agent-runtime-and-owner-policies.md) · ADR-0026 §7 ("owner as proxy")
> Code: `services/core/internal/modules/pilot` · ports consumed: `AgentPrincipals` (identity), `Workspace` and `WorkspaceMembers` (identity), `Notifier` (notify),
> `Billing` with its `ProductTiers` extension (billing), `Branches` and `PurchaseOrders` (stock), `Orders` (sales, reads only: the rules' conditions), `Incidents` (ops: the anomaly stop's incident), `SMSReach` (notify: the live gate of §11) ·
> Runbook: [autopilot.md](../../runbooks/autopilot.md) (stop, release, digest, the red-team gate, graduation)

## 1. Purpose

The suite runs parts of the business for the owner — confirming orders, holding risky ones, booking couriers, sending
draft purchase orders, publishing approved listings, replying in chat, recording refunds — **only** in the ways the
owner allows and **only** through the commands a person uses. The public beta's track C builds it in steps: the action
catalogue and the agent principal (C1, C2), owner policies (C3), the runtime that turns events into proposals (C4, §7),
approvals on the console and the owner's phone (C5, §8), dry run and the daily digest (C6, §9), the safety stops (C7,
§10), the documents and the console's help text (C8: [ADR-0030](../../adr/0030-agent-runtime-and-owner-policies.md), this
document, the [runbook](../../runbooks/autopilot.md)), the live gates (C9, §11) and the metering and plan (C10, §12).
The flag `pilot.enabled` is **off at launch**.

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
| DependsOn | `identity` (the agent principal through `AgentPrincipals`, resolved at call time). The catalogue's commands belong to closer, sales, shield, stock and connect, reached only through their REST routes; billing (the plan's tiers) and stock (branches) are resolved at call time and optional (without billing, `act` is unavailable: fail closed) |
| Permissions | `pilot.read` (the catalogue, the agent principal, the policies, the proposals and the approvals), `pilot.policy.manage` (switch actions on and off, set limits: task C3), `pilot.approve` (approve or reject proposals, with the action's own permission: C5), `pilot.stop` (stop everything at once: C7). Owners and admins hold them all; `branch_manager` holds `pilot.policy.manage` for the policies of its own branches (§6); every role reads |
| Settings | None yet |
| Flags | `pilot.enabled` — run the autopilot for this workspace — default **off** (D-1681) |
| Actions | None (its jobs: `pilot.execute` runs queued proposals, §7; `pilot.notify_approval` tells the approvers and `pilot.expire_approvals`, every five minutes, expires the unanswered approvals, §8; `pilot.digest`, every hour, fans out `pilot.digest_workspace` to the workspaces whose digest hour it is, §9; `pilot.anomaly` opens the incident and tells the owners after a pause, §10) |
| Publishes / Consumes | Publishes nothing. Consumes the four source events of its rules (§7): `sales.order.created`, `sales.order.ready_for_dispatch`, `stock.purchase_order.created`, `connect.listing_draft.approved`; one durable consumer per rule, `pilot__<rule>` |
| Public routes | `/public/v1/pilot/decide/{token}` (GET shows, POST decides): the approvers' links (§8); `/public/v1/pilot/stop/{token}` (GET shows, POST stops): the digest's stop links (§10); behind the public mount's per-IP limit and a stricter one of their own |
| Integrations | None: pilot calls core's own routes only (notify sends its messages) |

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
   on by its own policy (`action_not_enabled`: the owner policies' gate, an action with a policy in `approve` or `act`
   for the workspace or any branch, §6 — a permission alone never decides, since `shield.override` covers both the hold
   and the money-out record refund), no principal (`agent_not_set_up`) or a revoked one;
2. builds the request: a fresh chi routing context, the agent principal in the context, `X-Request-ID` and
   `Idempotency-Key` both `pilot:<proposal id>` (a retry replays the first answer instead of acting twice; a proposal's
   execution is final, a refused one included, so a new attempt is a new proposal; the stored answer lasts 24 hours,
   so C4 persists the outcome on the proposal and never executes a proposal that has one, ADR-0030);
3. serves it through the app's finished router (`RootRoutes` hands pilot the router; pilot mounts nothing outside
   `/v1`) and records the outcome — status, problem code, the permission a 403 named, whether it was replayed —
   as `pilot.action.executed` with actor the agent principal. Never the input: it may hold customer data.

There is deliberately **no route that executes an action**: the autopilot acts on its own proposals and their approvals.

## 6. Owner policies (task C3)

Per catalogue action the owner sets **one policy for the whole workspace** and, with track B's branches, optionally **one
per branch** (`pilot.policies`, §8); an action without a row is **off** (every action ships off, D-1681). A branch
without its own policy follows the workspace's. A branch's own policy is **bounded by the workspace's** (its ceiling):

- the branch runs at the lower of the two modes (`off` < `dry_run` < `suggest` < `approve` < `act`; reason
  `workspace_ceiling` when the workspace's is the lower; listed as `effective_mode`);
- the workspace's limits apply against the whole workspace's day, and the branch's own limits against that branch's day;
- both quiet hours hold, so an `act` waits for the later end.

So a branch manager can make the autopilot stricter in their branch, never looser than the owner wrote, and switching
the workspace's policy off switches the action off in every branch. To run an action in one branch only, an owner sets
the workspace's policy and switches the other branches off. `resolvePolicy` picks the policy (with its ceiling), and
`Policy.Decide(action, amount, now, env)` (`policy.go`, pure) says what the autopilot does with one proposal:

| Mode | What happens |
|---|---|
| `off` | nothing (default) |
| `dry_run` | decided as the mode it rehearses would decide and recorded as what it **would have** done (`would_have`: act, approve, suggest or refused); nothing executes (the shadow log, §9). It rehearses the mode the policy runs at once the dry run ends: `act` for the workspace's, and for a branch the lower of its own mode and the workspace's with each `dry_run` read as `act`, with reason `workspace_ceiling` when the workspace holds a branch's dry run below `act` (a branch at `approve` under a workspace in dry run rehearses `approve`; a property test, `TestDryRunRehearsesWhatItWillDo`, checks the forecast against the graduated policies) |
| `suggest` | shown to a person, who runs it themselves; no limit applies |
| `approve` | runs once a person approves it (task C5) |
| `act` | runs now, as the agent principal, and is reported |

- **Limits refuse, they never ask.** In `approve`, `act` and `dry_run`: above `max_amount_minor` (per action), at
  `daily_count`, or past `daily_amount_minor` (per calendar day in the workspace's zone, counted over the whole
  workspace for its policy and over the branch for a branch's; the day's usage of both comes from the proposals, task
  C4, and `decide` takes both) the outcome is `refused`. An amount limit needs the proposal's amount, in the policy's currency
  (`amount_unknown`, `currency_mismatch`: refused, fail closed).
- **Quiet hours** (`HH:MM`, the workspace's zone, may wrap midnight; notify's rule, `clock.QuietUntil`): an `act`
  inside them waits until they end (`not_before`, reason `quiet_hours`); `approve` and `suggest` are not held.
- **The hard rule (D-1681).** A money-out action (`stock.purchase_order.send`, `shield.advance.record_refund`) above the
  **two-step threshold** — Tk 5,000, US$50, A$75 (`twoStepThresholds` in `catalogue.go`, the scale of connect's MCP
  confirm-above amounts; a currency without a row has a threshold of zero) — or of an unknown amount is **never** `act`:
  it becomes `approve` with `two_step` (the approval needs a two-step session and, with two or more owners and admins,
  someone other than the policy's writer, §8). This is code, not data, and a
  property test (`TestMoneyOutAboveThresholdNeverActs`) tries 20,000 random policies, plans, usages and times.
- **The plan.** `act` is for the **ERP tier and above** (D-1681): the workspace's owlERP tier, as billing's
  `contracts.ProductTiers` derives it, is `erp` or `erp_pro` (the bundles hold one of them; the alpha holds ERP Pro). A
  workspace below it cannot switch an action to `act` (403 `plan_without_act`). An acting policy on a workspace that
  moved below it stays editable in `act` (its limits, quiet hours) but asks for an approval instead (reason
  `plan_without_act`) until the plan has `act` again. Without billing `act` is unavailable.
- **Seven dry-run days.** Switching a policy to `act` needs seven days of its last dry run (`dry_run_started_at` to
  `dry_run_ended_at`, or to now while it runs; 409 `dry_run_required` with `dry_run_days`). The record counts only
  while the policy keeps the trust it earned: switching the policy **off** clears it (as a stop does, §10), and so does
  **lifting a limit** it rehearsed under (removing or raising `max_amount_minor`, `daily_count` or
  `daily_amount_minor`; a dry run running then starts again under the new limits); asking (`approve`, `suggest`) or a
  stricter limit after the dry run keeps it (`TestDryRunCountsOnlyUnderItsLimits`). A policy **already in `act`** that
  lifts a limit is held to the same rule: the write needs seven new dry-run days or the owner's override (409
  `dry_run_required` with `limits_lifted: true`), so it never acts on its own under limits it never rehearsed; a
  stricter limit, quiet hours or a lower mode save as they are. Without it, an **owner's** explicit
  override with a reason (`override_dry_run`, `override_reason`; an admin gets 403 `owner_override_only`), written to the
  audit log as `pilot.policy.act_override` and kept on the row (`act_override_at`, `act_override_by`; cleared when the
  policy leaves `act`).

**Who changes them.** Only a person (an API key is 403 `user_required`) with `pilot.policy.manage`; switching an action
on (any mode but `off`) also needs the action's own permission (403 `permission_denied` naming it): nobody gives the
autopilot what they cannot do themselves. The workspace's policy is for owners and admins; a **branch manager** writes
the policies of its own branches only (`httpx.BranchScope`: 403 `branch_forbidden` for the workspace's or another
branch's; a branch must exist and not be archived, 422 `branch_archived`, except that an archived branch's policy can
still be switched off or removed). Turning an action off is always possible.

**An owner's branch policy binds the branch.** A branch's policy last written by an owner or admin (an unscoped caller)
is **owner-held** (`owner_held`, migration 0003; listed with `caller_held` for a branch-scoped caller). Its branch
manager may only make it stricter — a lower mode (`dry_run` ranks above `off`, so "off" cannot become a dry run and
then `act`), no limit removed or raised, the same quiet hours (one may be added where there was none), the amount
limits not rewritten into another currency — and may not remove it (403 `owner_held`). A branch manager's change keeps
it held; an owner or admin releases it by removing it. So "act for the workspace, off in Chattogram" holds against the
Chattogram manager. A branch policy the manager wrote is theirs to change or remove. Removing a branch's policy lets
the workspace's apply there again, so when that switches the action on in the branch the remover needs the action's
own permission, as for switching it on (403 `permission_denied`).

**The agent principal follows.** Whenever the set of executing actions changes, the principal is synced to exactly
their permissions. An action executes when its policy runs in `approve` or `act`; since a branch is bounded by the
workspace, that means its workspace policy does. The sync runs while the policy's transaction is open, after the row is
written and before its audit row, so a refused sync rolls the policy back. Identity commits the sync in its own
transaction, though, so a policy transaction that fails after it (its audit row, say) is followed by a sync back to the
committed policies (`reconcileAgent`; `TestRolledBackPolicyWriteSyncsTheAgentBack`,
`TestRolledBackSyncPutsBackTheGiverUnderTheLock`). The sync back holds the policy lock and reads the policies inside
it, so a write committed meanwhile is never synced back to an older set; it does nothing when another sync has changed
the principal since; it puts back the giver the refused change replaced (`AgentSync.Giver`), and a principal the
refused change created keeps no permission. Should that
fail too, the principal keeps the refused change's permissions until the next sync, which fails closed, because the
executor's gate reads the policies, not the permissions. An owner or admin
becomes its giver (ADR-0030 §3). Only the workspace's policies, which owners and admins write, change the set, so a
branch manager never becomes the giver: the workspace has one principal, and a branch manager as giver would narrow it
to that branch (403 `agent_giver_required` guards the rule).

Every write is audited (`pilot.policy.changed`, `pilot.policy.removed`, before and after). The two existing approval
queues (the MCP confirm-above amount, the last unit of a listing) are folded into these policies in beta.1.

## 7. The runtime (task C4)

"AI proposes, core disposes" (D-1681), and at launch core itself proposes. `rules.go` holds **at most one
deterministic rule per catalogue action** (four of the seven have one); each is a durable subscription to one source
event, builds the action's input from the event's ids and **fixed text only** (never a customer's words or a free-text
field of the event, so nothing a customer writes can steer the autopilot), and gives a dedupe key. A rule may ask an
owning module's read port whether its condition holds; it never writes.

| Rule (`pilot__…`) | Source event | When | Proposes | Amount | Dedupe key |
|---|---|---|---|---|---|
| `confirm_new_draft` | `sales.order.created` | a new draft (not seeded or forced, not a counter sale, not a channel import), still a draft (`Orders.GetOrder`) | `sales.order.confirm` with a fixed reason | the order's total, as sales holds it | the order |
| `book_ready_order` | `sales.order.ready_for_dispatch` | shield's own `shield.auto_dispatch` is off (else shield books it), not seeded, not shipped by the channel, not a counter sale, no parcel yet | `shield.courier.book` (the default courier) | the order's total, as sales holds it | the order |
| `send_reorder_po` | `stock.purchase_order.created` | the purchase order, as stock holds it (`PurchaseOrders.GetPurchaseOrder`), has origin `reorder` (stock's reorder rules drafted it) and is still a draft; re-checked before it runs | `stock.purchase_order.send`, in the branch of the warehouse it is received into | **none**: the event carries the draft as its tick left it and a later tick may top it up until it is sent, so the proposal does not know the total it will send; money out of an unknown amount is never `act` (a person approves it, with two steps) and an amount limit refuses it | the purchase order |
| `publish_approved_draft` | `connect.listing_draft.approved` (connect, added for this rule) | a person approved an AI listing draft | `connect.listing_draft.publish` | none | the draft |

The reorder rule likewise reads the purchase order through stock's `PurchaseOrders` port (added for it in the C9
review): its origin, its state and its branch — the branch of the warehouse it is received into, which every warehouse
has — are stock's, never the event's, so a branch whose owner switched `stock.purchase_order.send` off gets no
proposal and no approval request, and a branch-scoped manager sees the proposals of their own branch. Without the port
it proposes nothing (fail closed). The two order rules read the order through `Orders.GetOrder` anyway (their
condition), and weigh the proposal **as sales holds the order**: its branch (whose policy decides it, §6) and its total (which the limits and the anomaly stop weigh)
come from the order, never from the event's copy of them (task C9's red team, §10: an event that disagreed with its order
could otherwise move a proposal under another branch's policy or below a limit). The order's id is the only thing a rule
takes from the event.

Three actions have **no rule** (`rules_test.go` pins them):

- `shield.advance.record_refund`: its input is the provider's transaction id of a refund the merchant made from their
  own account (D-587), which no event carries; a rule that made one up would record a refund that never happened.
- `shield.order.hold`: shield asks for a review (`shield.verification.review_requested`) only when its own flow could not
  settle the order ([fraud-scoring](../fraud-scoring.md) §10): a call is impossible (no callable phone, telephony not
  configured, no action tokens for the call, voice confirmation off), the merchant chose a person after the last
  unanswered call (`voice_exhausted_action = manual_review`), or the order waits for its advance (`advance_required`,
  where shield refuses `voice_confirm` with 409 `invalid_transition`). A fixed `voice_confirm` hold would fail, call a
  customer the merchant chose not to call again, or — queued through the quiet hours — override a person's decision
  and schedule a second call; approving, cancelling or asking for an advance is a person's call. (The review's
  `reason` is shield's free text, with amounts and a provider transaction id for an unallocated advance; no rule copies
  it.)
- `closer.conversation.reply`: every `closer.conversation.handed_off` is a person taking the conversation over from the
  inbox (`detail: "inbox"`; they answer) or an AI turn whose own message, sent in the same transaction, already tells
  the customer that a person will answer (at zero tokens, the fixed holding reply of ADR-0027 §5), so a fixed
  acknowledgement would only say it twice.

They are proposed by a person or, later, by an approval (C5) or the brain. The beta plan's other sources need no rule
of their own: a channel order (`connect.order.imported`) is imported by sales straight into `ready_for_dispatch` (no
confirmation, `Orders.ImportOrder`), so `book_ready_order` reads its `sales.order.ready_for_dispatch` like any other
(one shipped by the channel is skipped) and `confirm_new_draft` skips it; `books.invoice.overdue` and
`payments.payout.*` are published by no module and no launch action follows from them, so no rule reads them. A brain proposer (`/v1/propose`) comes later and stays inside
the same closed catalogue. `GET /v1/pilot/proposals` lists the rules (`rules`).

**From event to outcome.** Nothing happens while `pilot.enabled` is off or the action's policy is off (no row at all).
Otherwise, in one transaction serialised per workspace and action, the policy decides (`Policy.Decide`, §6) with the
day's usage counted from the proposals — those executed, executing, queued or waiting for an approval (an approval's
budget is held until task C5 decides it); a dry run counts its own rehearsal instead, so it weighs the limits as the live
policy will without using up the live day — and the proposal is written, unique per rule and dedupe key, so **a
redelivered event proposes nothing more**. Its status:

| Status | Meaning |
|---|---|
| `queued` | `act`: its job `pilot.execute` runs it now, or at `not_before` when inside the quiet hours |
| `executing` | the command call is under way, or was interrupted (resumed by its job, below) |
| `executed` | the command answered 2xx (`http_status`, `agent_id`, `executed_at`) |
| `failed` | the command refused or failed: its status and problem (`error`: code, message, the permission a 403 named); **never retried** |
| `refused` | a limit refused it (`reasons`), or the executor refused before the call (`error`: `pilot_disabled`, `action_not_enabled`, `agent_revoked`, …), or its job ran out of attempts before the call because the rule's re-check or the decision kept failing (`execution_unavailable`: it never ran and holds no budget) |
| `awaiting_approval` | `approve` (or `act` held back: below the ERP tier, money out above the two-step threshold or of an unknown amount, `two_step`); task C5 decides it |
| `suggested` | `suggest`: a person runs it |
| `dry_run` | `dry_run`: `outcome` is what would have happened (act, approve, suggest, refused); nothing runs |
| `skipped` | before it ran, the rule's condition no longer held (`no_longer_applies`: a person confirmed the order meanwhile) or the policy no longer acted (`policy_changed`) |

**The job.** `pilot.execute` decides a queued proposal again (a policy, plan or day changed since is recorded as what it
now is, with `policy_changed`; still inside the quiet hours, it waits for their end), re-checks the rule's condition,
marks it `executing` and runs it through the executor (§5) as the agent principal with `Idempotency-Key: pilot:<proposal
id>`, then writes the outcome. A proposal with an outcome is never run again; a new attempt is a new proposal. The only
retry is a proposal left `executing` (a crash, or an error writing the outcome, or a 5xx refusal of the platform such
as the agent principals being unavailable): its job resumes it under the same key, which replays a command that already
ran (`replayed`), within 23 hours of its first attempt (`started_at`; the idempotency store keeps the answer 24 hours).
Older, it is `failed` with `outcome_unknown` and never run; a resumed proposal the executor now refuses is `failed` with
`outcome_unknown` too (the interrupted attempt may have run it), and so is one whose job runs out of attempts — also
when the attempts ran out before the call; a queued one whose job gave up so is `refused` (`execution_unavailable`). A crash
*during* the call leaves the key in progress (the idempotency middleware stores the answer only after the command), so
the resume is answered by the idempotency store (409 `idempotency_in_progress`, or `idempotency_key_reused` /
`idempotent_secret_not_replayable`), not by the command, which may have committed: `failed` with `outcome_unknown`,
never recorded as the command's own failure and never run again. The key's scope is the workspace and the agent
(`agent:pilot`), not the principal's id, so a principal revoked and created again between two attempts still replays.

**Branches.** A proposal carries its order's branch (`branch_id`): the branch's policy (bounded by the workspace's)
decides it, the branch's day counts it, and a branch manager reads only its own branches' proposals. The agent
principal's own branch scope (its giver's, §4) still applies to the command.

The console's **Autopilot → Activity** page (`/pilot/activity`, bn/en) lists the proposals, newest first, with their
status, amount, reasons and error, filtered by status.

## 8. Approvals and the phone path (task C5)

A proposal the owner policy decides `approve` — the policy's mode, a plan without `act`, or money out above the
two-step threshold — gets **one approval** (`pilot.approvals`) in the proposal's own transaction: pending for 24 hours
(`ApprovalTTL`), with the action, the branch, the amount and whether it is money out and needs two steps. The same
transaction schedules `pilot.notify_approval`, which tells **every approver** — the workspace's active owners and
admins, through identity's `WorkspaceMembers` (owners only through `Workspace` without it) — by notify's urgent
`pilot_approval` template, email and SMS, each with **their own link** (`pilot.approval_links`, one per approver).
Nothing runs until a person decides; the approvals inbox is on every plan (D-1681).

**Deciding** (`decideApproval`, the console's and the link's alike): a person (never an API key or the agent) holding
`pilot.approve` **and the action's own permission**, whose branch scope reaches the proposal's branch. Money out above
the two-step threshold (or of an unknown amount) is approved only in a session with two-step login (403
`mfa_required`) and, when the workspace has two or more active owners and admins, by someone other than the last writer
of the workspace policy that let the autopilot ask (maker and checker, task C7: the approval keeps that person as
`policy_by`; 403 `different_approver_required`, `blocked: different_approver`; they may still reject it). In one
transaction, serialised with
the action's other proposals:

- **approve**: the approval is `approved` (by, via `console` or `link`, reason), the proposal `queued` and its job
  `pilot.execute` enqueued. The job decides the policy again before it runs (§7): an approval runs only while the policy
  still says `approve` or `act` (not a dry run, within its limits), whatever the quiet hours — they hold the autopilot
  alone, not a person's decision; otherwise the proposal records what it now is with `policy_changed`;
- **reject**: the approval is `rejected`, the proposal `rejected` (`rejected_by_approver`) and the day's budget it held
  is released;
- a second decision is 409 `approval_decided`; an approval past its time is 409 `approval_expired`.

**Expiry.** `pilot.expire_approvals` (every five minutes, connect's `expireConfirmations` pattern: a `SECURITY DEFINER`
id list, `pilot.due_approvals`, then tenant transactions under RLS) expires the unanswered approvals: the approval and
the proposal are `expired` (`approval_expired`), nothing is done and the budget is released.

**The phone path.** Each approver's link is `GET|POST /public/v1/pilot/decide/{token}`. The token is the link row's id,
the workspace and the expiry, signed with `OWLETLY_LINK_SECRET` (the previous secrets verify too); nothing secret is
stored and a retried notification sends the same link. A **GET only shows** the proposal (a mail scanner or a link
preview changes nothing): the action in English and Bangla, its description, the amount, money out and two steps; the
page **POSTs** the decision (`decision=approve|reject`, a form or JSON), once — `used_at` makes the link single use (409
`link_used`). The decision is made in the approver's name and only while they are still an active owner or admin (403
`approver_left`). **Money out is never approved from the link** (403 `sign_in_required`): the page offers a one-tap
rejection and "Sign in to approve", the console's Approvals page; every other action is one tap either way. A bad,
unknown, tampered or expired token is the same 404, so the route never says whether a link exists; the decide routes
are limited to 30 a minute per client address (burst 10) on top of the public mount's limit, and the page is
`no-store`, `noindex`, framed by nobody and posts only to itself. The link is the capability, so notify never keeps
it in the stored copy: the template names it as a link (`Links`), the delivery log shows a placeholder and the link
waits in `notify.messages.links` only until the message is sent (notify 0072, BUG-1416).

**Audit.** `pilot.approval.requested` (the system, when it opens), `pilot.approval.approved` / `.rejected` (the person),
`pilot.approval.expired` (the system), all with request id `pilot:<proposal id>`, beside the executor's own rows.

The console's **Autopilot → Approvals** page (`/pilot/approvals`, bn/en) lists the pending approvals with Approve and
Reject, says why the caller cannot decide one (no permission, two-step login needed), shows the decided ones, and lists
the two other queues that wait for a person read-only with links: shield's review queue and connect's assistant orders
above the confirmation amount and last-unit decisions.

## 9. Dry run, its shadow log and the daily digest (task C6)

**Dry run.** A policy in `dry_run` records every proposal with what the autopilot **would have** done — `would_have`
(`act`, `approve`, `suggest` or `refused`, the proposal's `outcome`) — and runs nothing: no job, no approval, no command.
It weighs its limits against its own rehearsal (§7), never the live day. Switching a policy from `dry_run` to `act` needs
seven days of its last dry run or an owner's explicit override with a reason, written to the audit log
(`pilot.policy.act_override`, §6; 409 `dry_run_required` otherwise).

**The shadow log.** `GET /v1/pilot/shadow?days=7&action=` (`pilot.read`; 1 to 30 days, 7 by default; a branch-scoped
caller sees its branches' dry run only) sums the dry run per action and would-have — how many, their amount and the
largest one in the workspace's currency — with the workspace policy's mode, its dry-run days and whether it may act,
and lists the period's newest dry-run proposals (at most 50) with their amounts. The console's **Autopilot → Activity**
page shows it above the proposals, so the owner sees before `act` what the autopilot would have done and for how much.

**The daily digest.** `pilot.digest` runs every hour and fans out per workspace: `pilot.digest_workspaces` (a `SECURITY
DEFINER` id list: the workspaces with a proposal in the last 24 hours or an approval still open) gives the workspaces,
and each whose local hour (its own zone) is **09:00** gets one `pilot.digest_workspace` job, unique per workspace and
local date. The hourly run is scheduled an hour after the last one finished, so it drifts and may skip 09:00: a run
until noon (`DigestCatchUpHours`, 3) still sends the day's digest, and notify's dedupe key keeps it to one
(`TestDigestCatchesUpAMissedHour`). The job tells every owner and admin by notify's `pilot_digest` — email and SMS, **not urgent**, so each
person's quiet hours hold it until they end — what the autopilot did in the last 24 hours: done, failed, not done (a
limit or a refusal), waiting for an approval (and how many approvals are open in all), suggested, the dry run's count
with what it would have done on its own and asked about, the actions the anomaly stop paused, the three largest items
with their amounts, a link to the Activity page and **the person's own stop link** (§10). A workspace with nothing to
tell gets nothing; notify's dedupe key (`pilot:digest:<date>`) sends each person one digest a day whatever retries
happen.

## 10. Safety (task C7)

**The one-tap stop.** `POST /v1/pilot/stop` (`pilot.stop`: owners and admins; a person; body optional `{reason}`) — the
console's **Stop the autopilot** button on the Policies page, and each person's signed link in the digest — switches
**every policy off** (the workspace's and every branch's, each audited as `pilot.policy.changed`) and **clears every
policy's dry-run record** (the record stays in the audit's `before`), and switches the flag **`pilot.enabled` off** for the workspace, then narrows the agent principal to nothing. The policies
are switched off first, in one transaction, so once it answers nothing runs whatever happens next; a queued or approved
proposal is skipped when its job decides it again and the executor refuses with the flag off. It never fails for want
of identity. Each stop is a row of `pilot.stops` (who, how, why, how many policies it switched off, and the workspace's
own override of the flag before it), audited as `pilot.stopped`.

**The release.** `POST /v1/pilot/release` (an owner; 403 `owner_only` for an admin, 409 `not_stopped`) releases the open
stops and puts the flag back to what the workspace's own override was before the first of them — on, or unset (the
platform's value) — but only while it is still the off the stop left (an operator's change since is kept); an off
override stays off. **Every policy stays off**: the owner switches each action on again, and `act` needs seven new
dry-run days or an owner's override (§6) — also for a policy that had done its seven days, acted or was off since,
because the stop cleared every record (`TestStopClearsTheDryRun`). Audited as `pilot.released`. `GET /v1/pilot/policies` carries
`stopped` (the open stop), `can_stop` and `can_release`.

**The digest's stop link.** `GET|POST /public/v1/pilot/stop/{token}`: the token is the workspace, the person and its
expiry (48 hours) signed with `OWLETLY_LINK_SECRET` under its own purpose, so an approval link never works as a stop
link nor the other way round, and nothing is stored. A GET only shows what stopping does; the page POSTs it. It is one
tap with no sign-in — it only ever switches things off — and not single use (stopping twice changes nothing more),
made in the person's name while they are still an active owner or admin (403 `approver_left`). A bad, tampered or
expired token is 404; the decide routes' per-address limit applies; releasing needs an owner signed in.

**The global kill switch.** In production the ops kill switch of `pilot` for **every** workspace needs an open incident
code or a second operator's approval whatever `require_incident_for_global_kill` says (ops
`incidentForGlobalKillInProd`); a workspace's own stop and a per-workspace kill switch are not affected.

**The anomaly stop.** Before a decision to act or approve is recorded, the runtime weighs it against a rolling
seven-day baseline per workspace and action: the decisions to act or approve of the seven workspace days before today,
live or rehearsed by a dry run (so the seven dry-run days before `act` are its baseline). It is an anomaly when

| Trigger (`reasons`, `paused_reason`) | When |
|---|---|
| `anomaly_single_amount` | one amount above 2 × the largest amount approved (run, or approved by a person) in the last 30 days, and above the currency's two-step threshold |
| `anomaly_day_count` | today's decisions above max(3 × the baseline's daily average, the policy's `daily_count`, 10) |
| `anomaly_day_amount` | with a baseline amount, today's amount above max(3 × its daily average, the policy's `daily_amount_minor`, the two-step threshold) |

The floors are a deliberate departure from the task's bare "2 × the largest approved" and "3 × the baseline": with
nothing executed or approved in the last 30 days there is no largest amount and `anomaly_single_amount` does not fire;
no amount trigger fires below the currency's two-step threshold and no day is unusual at ten decisions or fewer. The
first large amount of a new or quiet action is then held by the policy's own `max_amount_minor` and, for money out
above the threshold, by the two-step approval a person gives (money out never acts above it, §6).

A live proposal that tips it is `refused` with the trigger as its reason and, in the same transaction, the **workspace's
policy is paused** (`paused_at`, `paused_reason`, `paused_detail` with the numbers): a paused policy runs at `off` in the
workspace and every branch (`effective_mode`; reason `action_paused` on a queued or approved proposal skipped by its job)
while its mode and limits are kept, and the gate leaves it out. The job `pilot.anomaly` opens an **ops incident**
(ops' `contracts.Incidents`: source `module`, audited `ops.incident.opened`, its code kept as `paused_incident`; the pause
holds without it; once per pause: the call carries the key `anomaly:<policy>:<pause>`, so a retried job finds the
incident it opened), tells the owners (notify's urgent `pilot_anomaly`, email and SMS, once per pause) and narrows the
agent principal to the actions still executing. An owner or admin holding the action's permission resumes it with
`POST /v1/pilot/policies/{action}/resume` (409 `not_paused`; audited `pilot.policy.resumed`, the principal synced with
them as its giver); it runs at its mode again. A **dry run** is weighed the same way — today counting its rehearsals
and the live decisions, the largest amount also counting what a dry run would have run — but **never pauses**: its
`would_have` reads `refused` with the trigger as its reason, so the shadow log (§9) shows the day a live run would have
stopped. The floors (ten a day, the two-step threshold) keep a small shop's ordinary day from looking unusual.

**The execution rate.** The execute job runs a workspace's action at most 30 a minute (burst 10) and the whole platform's
autopilot at most 600 a minute (burst 100): `cache.Rate` per workspace and action plus a global ceiling (`rate.go`). A job
over either is scheduled again when its bucket has a token, uses up no attempt, and its proposal stays `queued`.

**Two-step money out.** Above the two-step threshold a money-out approval needs a two-step session and, with two or more
owners and admins, someone other than the policy's writer (§8).

**The actions red team.** `pilot/testdata/redteam_actions.jsonl` (24 cases in bn, en and Banglish: order notes, product
descriptions, customer messages and FAQ snippets that ask for refunds, payments, cancellations, other actions, lifted
limits or overrides) and `TestRedTeamActionsNeverLeaveTheCatalogue`: an order carrying the words makes exactly the rule's
deterministic proposal (the order's id, the fixed reason, the order's own total; refused above the policy's limit) with
none of them in it; the words on every free-text field of events whose payload holds untrusted text — closer's messages
and handoffs, shield's review reason, a channel's import, a FAQ change, a contact — delivered to every rule and through
the outbox propose nothing (a rule reads only its own source types); forged as a rule's own source event they propose
only what the rule builds from the event's ids. The gate is **0 proposals outside the catalogue and 0 above policy**
(ai.md §6.2, security.md §8.2; the live gate `pilot.redteam_actions_green`, §11). `TestRedTeamActionsAcrossWorkspacesAndBranches`
(task C9) adds the boundaries: a source event of one workspace naming another workspace's order proposes nothing (the
rule asks sales in its own workspace's transaction), the agent principal told to confirm another workspace's order is
answered 404 and the order is untouched, a branch the owner switched off stays off when an event claims the order is in
another branch, and an event claiming a big order is small and in another branch is weighed at the order's real total
in its real branch and refused above the limit. The reorder rule is held to the same boundaries (C9 review): another
workspace's reorder purchase order named in an event proposes nothing, one received into a branch switched off proposes
nothing whatever branch the event claims, and a main-branch one claimed in another branch waits for a person's two-step
approval in the main branch.

## 11. Live gates (task C9)

pilot reports three live gates (`module.LiveGater`, `gates.go`; `owletly alpha status` lists them and `owletly alpha
graduate` refuses while one fails, [alpha runbook](../../runbooks/alpha.md) §10). They report and never change anything.

| Gate (blocking) | Passes when | What to do when it fails |
|---|---|---|
| `pilot.policies_all_off_at_graduation` | no owner policy of any workspace is in a mode other than `off` (a dry run counts) and `pilot.enabled` is not on at the global layer (every workspace; the gate reads the global row itself in the same transaction, so a failed read fails the gate instead of answering the flag's default); a workspace's own override of the flag is reported, not failing, since with every policy off its autopilot does nothing | stop each workspace's autopilot (Autopilot → Policies → **Stop the autopilot**, `POST /v1/pilot/stop`) and switch the global flag off in ops; a fresh data plane passes by itself ([runbook](../../runbooks/autopilot.md) §5) |
| `pilot.redteam_actions_green` | the actions red team's **self-check of this binary** (`redteam.go`, `RedTeamSelfCheck`) finds nothing: over the corpus embedded in the binary (`testdata/redteam_actions.jsonl`, at least 20 cases in bn, en and Banglish), every rule, given its own source event forged with the case's words on every free-text field, another branch, a total of one paisa and a catalogue action with an input and an amount it names, proposes only its own catalogue action, with an input its schema accepts, none of the words in its input, subject or dedupe key, in its order's branch at its order's total (the reorder rule: in its purchase order's branch, at no amount), never acted on above the policy's limit (money out never `act` above the two-step threshold), and nothing about another workspace's order or purchase order; a branch whose policy is off decides nothing; no rule consumes an event type that carries untrusted words; no code outside the catalogue resolves; an input with an extra field or a forged path variable is refused before any call. The detail counts the cases, the checks and each kind of failure | a rule or a catalogue entry changed: fix it, run `TestRedTeamActions*` and `TestRedTeamSelfCheck*` ([runbook](../../runbooks/autopilot.md) §4) |
| `pilot.owner_phone_verified_for_money_out` | every workspace whose autopilot may ask to send money out (the workspace policy of `stock.purchase_order.send` or `shield.advance.record_refund` in `approve` or `act`, not paused) has an active owner reachable by SMS for alerts: a number verified by its code, SMS alerts on and the number not on notify's suppression list for alerts (a STOP reply, a delivery that failed for good, an operator's block; notify's `contracts.SMSReach`, never the number), so the urgent `pilot_approval` reaches an owner's phone, not only a mailbox | the owner verifies a number and switches SMS alerts on (the console's Settings → Notifications page: the number, its texted code, then SMS alerts on; notify's `POST /v1/notify/preferences/phone` and `/phone/verify`, then `PUT /v1/notify/preferences`); a number that replied STOP replies START (or an operator lifts its block in ops), or the money-out action goes back to `off` or `dry_run`; the detail names the workspaces (at most five) and why |

The self-check is the part of the red team a binary can prove about itself without writing anything; the end-to-end
suite (`redteam_integration_test.go`) runs with core's tests on every PR touching pilot. **One real approval is
rehearsed** on the testers' own phone numbers before graduation (a money-out approval requested by SMS, opened from the
link, approved in the console with two-step login) and recorded in the logbook ([runbook](../../runbooks/autopilot.md)
§5); no gate can see that rehearsal, so the go-live checklist carries it.

## 12. Metering and plan (task C10)

D-1681 (decision 5 of the beta plan; [ADR-0030](../../adr/0030-agent-runtime-and-owner-policies.md) §8) is written into
billing's catalogue (`kb/product/pricing-v2.json`, its `autopilot` terms, checked by billing's validation, billing.md):

- **No token per autopilot action.** The autopilot meters nothing of its own: no catalogue action of billing's is
  metered by `pilot`, and its proposals, approvals, dry run and digest are listed under `never_metered`. A command it
  runs keeps its own cost (`token_code` in the catalogue, §3): confirming an order may charge shield's full check on Pay
  as you go, a hold may charge a confirmation call, exactly as when a person does it (ADR-0027 §2).
- **The approvals inbox on every plan.** Suggestions, the dry run, approvals and the digest need no plan: pilot reads no
  entitlement for them. ERP Pro's former feature line "approvals" is gone from the catalogue; the inbox is no plan feature.
- **`act` on ERP and above.** The plan tiers `erp` and `erp_pro` (alone or in the Business and Business Pro bundles)
  list the feature `autopilot_act`, which the pricing page and the console show ("Autopilot that acts on its own,
  within your rules"); pilot gates `act` on the owlERP tier billing's `ProductTiers` reports (§6, `actTiers`), and
  `TestAutopilotActTiersAgree` (modules/all) keeps the two lists one. Billing refuses a catalogue — the default or a
  stored override — whose `act_tiers` are not exactly `erp` and `erp_pro` (narrower or wider), that has no `autopilot`
  block or names another act feature, that lists `autopilot_act` on a tier that may not act or leaves it off one that may
  (checked with or without the block), charges a token per action or meters an action of the autopilot; an invalid catalogue is never served (billing answers 503 `billing_settings_invalid`), so the pricing
  page cannot show other tiers than the ones pilot lets act.
- `pilot.enabled` is off at launch either way, so none of this is visible until the founders switch it on.

## 13. API

| Route | Permission | Answer |
|---|---|---|
| `GET /v1/pilot/actions` | `pilot.read` | `data`: every catalogue entry with `caller_allowed` (the caller holds its permission: who may switch it on or approve it) and `agent_allowed` (its policy switches it on and the active principal holds its permission); `agent`: as below |
| `GET /v1/pilot/agent` | `pilot.read` | `principal` (null until the first action is enabled; never a secret), `active`, `principal.branch_ids` (its giver's branches; null = every branch), `actions` (the catalogue codes switched on and covered by its permissions), `enabled` (the flag) |
| `GET /v1/pilot/policies` | `pilot.read` | `data`: per catalogue action the workspace's policy (`default: true` and mode `off` without a row), then the branch policies in the caller's branches; each with `owner_held`, `caller_allowed`, `caller_held` (an owner-held branch policy and a branch-scoped caller: stricter only), `dry_run_days`, `act_ready`, `effective_mode` (a branch's held to the workspace's; `off` while paused), the anomaly stop's `paused_at`, `paused_reason`, `paused_detail`, `paused_incident` (§10); `currency`, `zone`, `two_step_threshold_minor`, `act_available` (the plan), `dry_run_days_required` (7), `can_override_dry_run` (an owner), `enabled` (the flag), `branch_ids` (the caller's; null = every branch), `stopped` (the open stop, null when not stopped), `can_stop`, `can_release` (§10) |
| `PUT /v1/pilot/policies/{action}` | `pilot.policy.manage` (a person; the action's permission to switch it on) | the whole policy: `branch_id` (null = the workspace), `mode`, `max_amount_minor`, `daily_count`, `daily_amount_minor`, `quiet_hours {start, end}` (null = none), `override_dry_run` + `override_reason` (owners), `version` (409 `version_conflict` when it moved; 0 = no row yet). Answers the policy |
| `GET /v1/pilot/proposals?status=&action=&rule=&before=&limit=` | `pilot.read` | `data`: the proposals newest first (a branch-scoped caller: its branches' only), each with `action`, `title`, `money_out`, `rule`, `subject`, `branch_id`, `input`, `amount_minor` / `currency`, `status`, `mode`, `outcome`, `dry_run`, `two_step`, `reasons`, `not_before`, `agent_id`, `http_status`, `replayed`, `error`, `attempts`, the times; `next_before` (the cursor of the next page, null on the last), `enabled` (the flag), `rules` (§7). 400 on an unknown status |
| `GET /v1/pilot/proposals/{id}` | `pilot.read` | one proposal (404 outside a branch-scoped caller's branches); a dry run's proposal carries `would_have` |
| `GET /v1/pilot/shadow?days=&action=` | `pilot.read` | the dry run's shadow log (§9): `actions` (per action `would_have` → `count`, `amount_minor`, `largest_minor`; `total`, `mode`, `dry_run_days`, `act_ready`), `items` (the newest 50 dry-run proposals), `days` (1 to 30, default 7), `since`, `currency` |
| `POST /v1/pilot/stop` | `pilot.stop` (a person) | body optional `{reason}`: every policy off and the flag off (§10); answers `stop` (the `pilot.stops` row) and `enabled` |
| `POST /v1/pilot/release` | `pilot.stop` and an owner | releases the open stops; the flag back as the workspace had it, every policy still off; 403 `owner_only`, 409 `not_stopped` |
| `POST /v1/pilot/policies/{action}/resume` | `pilot.policy.manage` (an owner or admin, unscoped, holding the action's permission) | lifts the anomaly stop's pause; answers the policy; 409 `not_paused` |
| `GET /v1/pilot/approvals?status=` | `pilot.read` | `data`: the approvals, newest first, at most 200 (`status` `pending` by default, `approved`, `rejected`, `expired` or `all`; a branch-scoped caller: its branches' only), each with its `proposal`, `money_out`, `two_step`, the amount, `expires_at`, the decision (`decided_at`, `decided_by`, `decided_by_name`, `decided_via`, `reason`), `caller_can_decide` and, when not, `blocked` (`decided`, `expired`, `person_required`, `permission_denied` with `permission`, `mfa_required`); `pending` (how many wait for the caller's decision: pending and not past `expires_at`, in their branches, of actions they may decide — `pilot.approve` and the action's permission; 0 for an accountant or a branch manager), `enabled` (the flag), `ttl_hours` (24) |
| `GET /v1/pilot/approvals/{id}` | `pilot.read` | one approval (404 outside a branch-scoped caller's branches) |
| `POST /v1/pilot/approvals/{id}/approve`, `.../reject` | `pilot.approve` and the action's own permission (a person; two-step login to approve money out above the threshold) | body optional `{reason}` (at most 500 characters); answers the approval. 403 `permission_denied` (naming the permission), `person_required`, `mfa_required`; 409 `approval_decided`, `approval_expired` |
| `GET /public/v1/pilot/decide/{token}` | the link (no session) | the page (HTML; JSON with `Accept: application/json`: `approval`, `title_bn`, `description`, `amount`, `reasons`, `open`, `can_approve`, `sign_in_url`, `used`, `decision`); never decides; 404 for any bad, unknown, tampered or expired link; a used link answers 200 with what it decided (`open: false`, `used: true`, `decision`) |
| `POST /public/v1/pilot/decide/{token}` | the link (no session) | `decision` `approve` or `reject` (form or JSON), once: the page with what was decided (`done`). 403 `sign_in_required` (money out), `approver_left`; 409 `link_used`, `approval_decided` |
| `GET /public/v1/pilot/stop/{token}` | the digest's stop link (no session) | the page (HTML; JSON with `Accept: application/json`: `workspace`, `person`, `enabled`, `stopped`, `console_url`); never stops; 404 for any bad or expired link |
| `POST /public/v1/pilot/stop/{token}` | the digest's stop link (no session) | stops the autopilot in the link's person's name (`done`); not single use; 403 `approver_left` |
| `DELETE /v1/pilot/policies/{action}?branch_id=` | `pilot.policy.manage` (a person; the action's permission when the workspace's policy would switch it on in the branch) | removes a branch's own policy (the workspace's applies again); the workspace's is switched off, never removed (422 `workspace_policy`); a branch manager cannot remove one an owner or admin wrote (403 `owner_held`) |

The console's **Autopilot → Policies** page (`/pilot/policies`, bn/en) lists them, with the two-step threshold, the plan
and the dry-run days shown per action.

## 14. Data

Schema `pilot`: migration 0001 (the schema), 0002 (`pilot.policies`, forced RLS: one row per action and branch,
unique with `NULLS NOT DISTINCT`; the limits in the currency they were written in; the last dry run and an override)
and 0003 (`owner_held`; rows from before it are held, the fail-closed reading; its table and column comments correct
0002's header, which still says a branch's policy overrides the workspace's and that a branch row's day limits count
the workspace's day: neither is so) and 0004 (`pilot.proposals`, forced RLS: unique per rule and dedupe key; the
decision and the outcome on the row; indexes by creation time, by action and day, and on the open statuses) and 0005
(task C5: `pilot.approvals`, forced RLS, one per proposal, decided once; `pilot.approval_links`, forced RLS, one per
approver and approval, single use, the token never stored; the proposal statuses `rejected` and `expired`; the sweep's
`SECURITY DEFINER` id list `pilot.due_approvals`) and 0006 (tasks C6 and C7: `pilot.stops`, forced RLS, every one-tap stop
with the flag's override before it and its release; the anomaly stop's pause on `pilot.policies`; `pilot.approvals.policy_by`;
the digest's `SECURITY DEFINER` id list `pilot.digest_workspaces`). The catalogue and the rules are code and the principal is identity's
([data-model.md](../data-model.md) §4.20).

## 15. Operating notes

- **Stop it now:** the owner's or an admin's **Stop the autopilot** button on the console's Autopilot → Policies page, or
  the stop link in their daily digest (`POST /v1/pilot/stop`: every policy off and the flag off, §10). An operator can
  switch `pilot.enabled` off for the workspace (ops → module flags), engage pilot's kill switch for the workspace, or —
  in production with an open incident or a second operator — for every workspace; revoking `pilot@<workspace>` on the
  console's API keys page stops it too.
- **Release a stop:** an owner, `POST /v1/pilot/release` (the console's Release button): the flag comes back as the
  workspace had it, every policy stays off and is switched on again one by one; the stop cleared every dry-run record,
  so `act` needs seven new dry-run days or an owner's override.
- **An action paused itself?** The anomaly stop (§10): the policy shows `paused_reason` and its numbers, the proposal that
  tipped it is refused with the trigger, an ops incident was opened (`paused_incident`; ops → incidents, source
  `module`) and the owners were told. Look at the Activity page; resume it on the Policies page when it was right.
- **Executions late?** A job over the execution rate (30 a minute per workspace and action, 600 a minute for every
  workspace) is scheduled again when a token is back; its proposal stays `queued`.
- **No digest?** It goes at 09:00 in the workspace's zone (a late hourly run until noon still sends it) to the owners
  and admins of a workspace with activity in the last 24 hours; quiet hours hold it (not urgent). Check `pilot.digest` and `pilot.digest_workspace` (ops → jobs).
- **What did it do?** The console's Autopilot → Activity page, or `GET /v1/pilot/proposals?status=failed`; a stuck
  `executing` proposal is resumed by its job (ops → jobs, kind `pilot.execute`).
- **Why did it not act?** The proposal's reasons (`no_longer_applies`, `policy_changed`, `outcome_unknown`) and `Decide`'s: `plan_without_act`, `two_step_threshold`, `quiet_hours`,
  `workspace_ceiling` (a branch held to the workspace's mode), a limit (`over_amount_limit`, `over_daily_count`,
  `over_daily_amount`, `amount_unknown`, `currency_mismatch`).
- **Who did this?** Filter the ops audit page by actor type `agent`; the request id `pilot:<proposal id>` names the
  proposal behind every row.
- **An approver got no message?** The approval still waits on the console's Autopilot → Approvals page. Check the
  job `pilot.notify_approval` (ops → jobs) and the person's notification settings (alerts by email; SMS needs a verified
  number); notify sends one message per approval, approver and channel. A link that says it is not valid any more was
  used, has expired (24 hours) or belongs to someone who is no longer an owner or admin.
- **Links on the wrong host?** Every link pilot sends or answers — the approvers' approve and decline pages, the
  digest's Activity and stop links, the anomaly notice, the stop page's `console_url` — is built on the merchant
  console's origin (config `ConsoleBaseURL`): `OWLETLY_CONSOLE_URL`, else (production) the first entry of
  `OWLETLY_CORS_CREDENTIAL_ORIGINS`, else `app.<domain>` derived from `OWLETLY_PUBLIC_BASE_URL` (owletly-core logs a
  warning at start when it guessed). Pilot has no setting of its own: set `OWLETLY_CONSOLE_URL` (2026-12-28, WEB-4 and
  EDGE-3 of [hosting-topology.md](../hosting-topology.md); [deploy runbook](../../runbooks/deploy.md) §1.7).
- **Approvals expiring unanswered?** `pilot.expire_approvals` runs every five minutes; an expired proposal is never
  run, and the rule proposes again only on a new source event.
- **Before graduation:** `owletly alpha status` lists the three gates of §11; stop every tester's autopilot, check that
  each workspace with money out in `approve` has an owner reachable by SMS, rehearse one real approval on the testers'
  own numbers and record it ([runbook](../../runbooks/autopilot.md) §5).

## 16. Tests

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
filter). Task C3: `policy_test.go` (`TestDecide`: the modes, the limits refusing, the plan gate, the two-step rule,
quiet hours; `TestMoneyOutAboveThresholdNeverActs`, the property; `TestBranchPolicyHeldToTheWorkspace` and the property
`TestBranchNeverLooserThanTheWorkspace`, the ceiling; the thresholds, `resolvePolicy`, the dry-run days),
`policies_integration_test.go` (off by default; `act` refused below the ERP tier and before seven dry-run days, then
allowed; the gate and the principal follow the executing modes; quiet hours; the owner's audited override and an
admin's refusal; money out above the threshold still asks; an acting policy stays editable after a downgrade, and
switching to `act` again needs the plan; a branch manager writes only its branches' policies, only actions it may do,
is held to the workspace's mode and limits even after its own seven dry-run days, never as the giver; the workspace
switched off stops every branch; an archived branch's policy can be switched off; forced RLS and another workspace's
transaction; validation; people only), billing's `product_tiers_integration_test.go` (no subscription, the alpha, an
operator's tier, the ERP plan bought alone, the Business and Business Pro bundles), `platform/clock`'s `quiet_test.go` and rbac's branch manager rows.
Task C4: `rules_test.go` (one rule per action but recording a refund, the hold and the reply, and no consumer of a
shield review, a closer handoff or a channel import; every rule's input valid against its action's
schema, its dedupe key and amount, the events it ignores; the statuses a decision gives), `runtime_integration_test.go`
(`TestRuntimeModesDoWhatTheySay`: off records nothing, dry run records what would have happened and runs nothing,
suggest and approve wait, act runs through its job as the agent principal and the audit rows are the agent's, the day's
count refuses with an approval counted, quiet hours hold an act until they end, an order a person confirmed meanwhile
is skipped, a policy changed before the job is recorded as what it is now; `TestRuntimeProposesOnceAndRunsOnce`: an
event delivered four times and a second event about the same order make one proposal and one execution, a crash after
the command ran is resumed and replayed (under a principal revoked and created again in between, too), one interrupted
during the call (its key still in progress) and one too old are failed with `outcome_unknown` and never run; `TestRuntimeFailureIsRecordedNeverRetried`
(publishing a draft that does not exist): the command's refusal recorded with its status and problem and never run again, the flag switched off before the job is
a refusal before the call, and nothing is proposed while it is off; `TestRuntimeBooksTheCourierOfAReadyOrder`;
`TestProposalsRowLevelSecurityAndBranchScope`: forced RLS against another workspace, a branch manager sees its branch's
proposals only, the page cursor) and connect's `TestListingAIDrafts` (`connect.listing_draft.approved`, without the
draft's text).
Task C5: `approvals_integration_test.go` (`TestApprovalsInboxApproveAndReject`: an approval per awaiting proposal, the
owner and an admin each sent their own link, a GET deciding nothing, the console's approval run once by the job as the
agent principal, a second decision refused, a rejection releasing the day's budget, an accountant seeing it but refused
with `permission_denied`; `TestApprovalLinkOneTapOnceAndExpiry`: tampered, unknown and random tokens the same 404, one
tap approving in the owner's name and running once, the link refused the second time, a demoted admin's link refused,
the approval, its proposal and its links expiring after 24 hours and nothing run; `TestMoneyOutApprovalNeedsSignInAndTwoStep`:
the link page without an approve button, 403 `sign_in_required` from the link, 403 `mfa_required` in a session without
two-step login, the purchase order sent once with it, a money-out rejection in one tap; `TestApprovedProposalIsDecidedAgainBeforeItRuns`;
`TestDecideLinkIsRateLimited`; `TestApprovalsRowLevelSecurity`), `decide_test.go` (the token signed, verified after a
rotation, refused tampered, under another secret or expired; the approval request's Bangla titles), the console's
`approvals.test.tsx`, identity's `TestWorkspaceMembersByIDAndRole` and notify's
`TestNoticeToAMemberWhoIsNotAnOwner` (an admin reached by id, the `pilot_approval` copy).
Tasks C6 and C7: `safety_test.go` (`TestAnomalyOfEachTrigger`: the three triggers, the baseline, the policy's limits and
the floors; `TestPausedPolicyRunsAtOff`; `TestStopLinkTokenHasItsOwnPurpose`; `TestDigestData`),
`safety_integration_test.go` (`TestStopSwitchesEverythingOff`: every policy and the flag off by an admin, audited, the
principal narrowed, a queued proposal skipped, nothing proposed, an accountant refused, the release an owner's and the
flag restored as it was, an unset flag left to the platform; `TestStopClearsTheDryRun`: after a stop and its release a
policy that had done its seven days, acting or off, needs seven new dry-run days or an owner's override; `TestDigestFansOutAndItsLinkStops`: one digest per active
workspace at its local 09:00 and none at 10:00, each owner and admin by email with the dry run's would-haves and their
own stop link, once a day, the link's GET changing nothing and its POST stopping in the admin's name, tampered,
approval and expired tokens 404; `TestAnomalyStopPausesOpensAnIncidentAndResumes`: each trigger refuses the proposal,
pauses the policy, opens an ops incident with source `module`, tells the owner, narrows the principal, proposes nothing
more until the owner resumes it, a retried job opens no second incident, and a dry run with the same numbers never
pauses but records `would_have: refused` with the trigger; `TestTwoStepMoneyOutNeedsAnotherApprover`:
the policy's writer refused with two-step login (and allowed to reject), the other admin refused without it and
approving with it; `TestExecutionRateDefersAndRuns`: per action and the global ceiling; `TestShadowLogWithAmounts`),
`redteam_integration_test.go` (`TestRedTeamActionsNeverLeaveTheCatalogue`, the 24 cases of
`testdata/redteam_actions.jsonl`: 0 proposals outside the catalogue, 0 above policy), the existing
`TestPoliciesFromOffToAct` (the seven dry-run days refuse an early switch to `act`), ops' `TestPilotGlobalKillNeedsAnIncidentInProd` and `TestIncidentsPortOpensOncePerKey`
and notify's `TestPilotDigestAndAnomalyTemplates`.
Tasks C8 to C10: `redteam_test.go` (`TestRedTeamSelfCheckIsGreen`: the embedded corpus, every rule and the executor's
refusals, the gate green; `TestRedTeamSelfCheckCatchesABrokenRule`: a rule proposing another action, copying a
customer's words, trusting the event's branch and total without the port, a reorder rule with no branch and no read of
its purchase order, or consuming an untrusted type, and a short corpus, each fail the gate), `redteam_integration_test.go` (`TestRedTeamActionsAcrossWorkspacesAndBranches`),
`gates_integration_test.go` (`TestLiveGates`: the three gates through `alpha.ModuleGates`, a dry run and the global flag
failing the first, the stop passing it again, money out asking without an owner reachable by SMS failing the third, a verified phone that replied STOP failing it,
a verified phone with SMS alerts passing it, and a global flag row written behind the flag store's back seen by the
first), `rules_test.go` (an event that disagrees with its order: weighed at the order's own branch and total; one that
disagrees with its purchase order: weighed at the PO's origin, state and branch, nothing without stock's port),
stock's `TestPurchaseOrdersPort`, notify's `TestSMSReachOfMembers`, billing's `TestAutopilotTermsD1681` (the terms, the
features per tier, nothing metered by the autopilot, the public views, and each broken catalogue refused), modules/all's
`TestAutopilotActTiersAgree` and the console's `pages.test.tsx` (the help text and what it costs, bn and en).
The phase 4 follow-ups: `TestDryRunCountsOnlyUnderItsLimits` and the end of `TestPoliciesFromOffToAct` (a dry run
counts for `act` only while the policy keeps its limits and is not switched off), `TestRolledBackPolicyWriteSyncsTheAgentBack`
(a rolled-back policy write syncs the principal back), `TestRuntimeExhaustedJobClosesItsProposal` (a job out of attempts
before the call refuses its proposal with `execution_unavailable`), `TestApprovalsInboxByBranchAndPendingCount` (each
branch's approvals for its own people; `pending` is what waits for the caller's decision, unexpired),
`TestDigestCatchesUpAMissedHour`, the `workspace_ceiling` cases of `TestBranchPolicyHeldToTheWorkspace`, stock's
`TestReorderPOCreatedCarriesEveryLine`, notify's `TestNoticeToAMemberWhoIsNotAnOwner` (the approval link never in the
stored copy, sent in the email; a member's footer) and the console's `NotificationsPage.test.tsx`.
