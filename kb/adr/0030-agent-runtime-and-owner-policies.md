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

> **Proposed 2026-12-25** with the public beta's track C. Every section is built: the actor type, the catalogue, the agent
> principal, the owner policies, the runtime, the dry run and the digest, the approvals and the safety stops (tasks C1 to
> C7, sections 1 to 7), the metering and plan (task C10, section 8) and the live gates (task C9, section 9). This is the
> final text (task C8) and it asks for acceptance; D-1681 already binds what it records. It adds the 20th module, `pilot`.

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
policies (§4) whether the action itself is switched on for execution (C3's gate); an action without an executing
policy is refused with 403 `action_not_enabled` (fail closed). `GET /v1/pilot/agent`
and `agent_allowed` in `GET /v1/pilot/actions` list only actions that are both switched on and covered.

### 4. Modes and owner policies (task C3)

`pilot.policies` holds, per catalogue action, one policy for the workspace and optionally one per branch; no row is
`off`, so every action ships off. A branch's own policy is **bounded by the workspace's**: the branch runs at the lower
of the two modes, the workspace's limits (against the workspace's day) and the branch's own (against the branch's day)
both apply, and both quiet hours hold. A branch policy can only make the autopilot stricter there, and switching the
workspace's policy off switches the action off in every branch. Modes: `off`, `dry_run` (decided as the mode it
rehearses would be — `act`, or for a branch the lower of its own and the workspace's mode once the dry run ends —
recorded, never executed), `suggest`, `approve`, `act`; limits per action amount and per day (count and amount; the
workspace's day for its policy, the branch's for a branch's) **refuse** rather than ask; quiet hours (notify's rule, moved to `clock.QuietUntil`) make an `act`
wait until they end. `Policy.Decide(action, amount, now, env)` is pure and is the only place a mode becomes an outcome.

* **The gate.** The policies are the executor's gate (`service.enabled`): the actions whose policy runs in `approve`
  or `act` (bounded as above, so in effect those whose workspace policy does); `off`, `dry_run` and `suggest` never
  execute, whatever permission the principal holds.
* **Hard rule in code.** A money-out action above the two-step threshold — Tk 5,000 or the currency's equivalent from
  the catalogue (US$50, A$75; none set: zero) — or of an unknown amount is never `act`: it becomes `approve` with two
  steps. A property test checks it over random policies.
* **The plan.** `act` needs the ERP tier or above: billing's `contracts.ProductTiers` (an optional extension of the
  Billing port) says which owlERP tier the workspace holds, `erp` or `erp_pro` allow it (fail closed without billing).
  Below it a policy cannot be switched to `act`; one already acting stays editable and asks instead.
* **Seven dry-run days (D-1681, §5).** A policy goes to `act` only after seven days of its last dry run, or with an
  owner's explicit override and reason, written to the audit log (`pilot.policy.act_override`). The dry run counts only
  while the policy keeps what it rehearsed: switching the policy off clears its record (as a stop does, §7), and so does
  lifting one of its limits (a running dry run starts again); asking in between, or a stricter limit, keeps it. So a
  dry run of months ago, or one under limits the owner has since lifted, never lets it act. The same holds for a
  policy that already acts: lifting one of its limits needs seven new dry-run days or the owner's audited override,
  and until then it can only be saved in a mode that asks or under the limits it had.
* **Who.** Only a person with `pilot.policy.manage`, holding the action's own permission to switch it on; the
  workspace's policy is for owners and admins, a branch manager writes its own branches' (`httpx.BranchScope`). A
  branch policy an owner or admin wrote is **owner-held**: its branch manager may only make it stricter (a lower mode,
  no limit lifted, the same quiet hours) and may not remove it, so an owner's "off in this branch" stays off.
  Removing a branch policy that lets the workspace's switch the action on in the branch needs the action's
  permission. An archived branch's policy can still be switched off or removed.
* **The principal follows.** A change of the executing set syncs the principal (§3) while the policy's transaction is
  open, after the row is written and before its audit row, so a refused sync rolls the policy back. Identity commits the
  sync in its own transaction, though: if the policy's transaction fails after it, pilot syncs the principal back to
  the committed policies at once (keeping its giver); only if that fails too does it hold the refused change's
  permissions until the next sync, which fails closed, since the executor's gate reads the policies, not the
  permissions. An owner or admin becomes its giver. Only the workspace's policies (owners' and admins') change the
  executing set, so a branch manager never becomes the giver, which would narrow the workspace's one principal to that
  manager's branches (`agent_giver_required` guards it).

### 5. The runtime (task C4)

"AI proposes, core disposes", and at launch core itself proposes: **deterministic rules** (`pilot/rules.go`), at most
one per catalogue action, each a durable subscription (`pilot__<rule>`) to one source event of its owning module, build
the action's input from the event's ids and fixed text only — never a customer's words or an event's free text, so
nothing a customer writes steers what the autopilot does — and may ask an owning module's read port whether their
condition holds (sales' `Orders`: the order is still a draft, ready without a parcel). The four launch rules: a new
draft order → confirm it; an order ready for dispatch while shield's own auto-dispatch is off → book its courier;
stock's reorder rules drafted a purchase order → send it (money out of an amount the proposal does not know, so never
`act`); a person approved an AI listing draft (connect's new `connect.listing_draft.approved`) → publish it.

Three actions have **no rule**. Recording a refund: its input is the provider's transaction id of a refund the merchant
made from their own account (D-587), which no event carries, and a rule that invented one would record a refund that
never happened. Holding an order: shield asks for a review only when its own flow could not settle the order by a call
(no callable phone, telephony not configured, no action tokens, voice off, the merchant's `voice_exhausted_action =
manual_review`) or the order waits for its advance (where shield refuses `voice_confirm`), so a fixed hold would fail,
call a customer the merchant chose not to call again, or override a person's decision taken while it waited out the
quiet hours. Replying in chat: every handoff is either a person taking over from the inbox or an AI turn whose own
message already tells the customer a person will answer, so a fixed acknowledgement would say it twice. The plan's
other sources need no rule: a channel order (`connect.order.imported`) is imported straight into `ready_for_dispatch`
and reaches the courier rule through `sales.order.ready_for_dispatch`; `books.invoice.overdue` and `payments.payout.*`
are not published by any module and no launch action would follow from them. A brain proposer
(`/v1/propose`) comes later and stays inside the same closed catalogue. The two order rules weigh a proposal **as sales
holds the order** (task C9): its branch and its total come from `Orders.GetOrder`, which the rules read for their
condition anyway, never from the event's copy, so an event that disagreed with its order could not move a proposal under
another branch's policy or below a limit; the order's id is all a rule takes from the event.

Each proposal is a row of `pilot.proposals`, unique per rule and dedupe key (the entity the rule is about),
so a redelivered event never proposes twice. In one transaction, serialised per workspace and action so the day's
usage (from the proposals: those run, running, queued or waiting for an approval; a dry run counts its own rehearsal)
counts every earlier one, the owner policy decides (§4) and the proposal is written with the decision, the amount and
the reasons: `queued` (act), `awaiting_approval`, `suggested`, `dry_run` or `refused`. A policy that is off, or the flag
`pilot.enabled` off, writes nothing. A queued proposal's job (`pilot.execute`, enqueued in the same transaction, at the
end of the quiet hours when inside them) decides it again — a policy, plan or day changed since is recorded as what it
now is (`policy_changed`) — re-checks the rule's condition (`skipped`, `no_longer_applies`), marks it `executing` and
runs it through the executor (§3) as the agent principal with `Idempotency-Key: pilot:<proposal id>`. The outcome is
written on the proposal: `executed`, `failed` (the command's own status and problem) or `refused` (the executor before
the call). **A failure is final**: a proposal with an outcome is never run again, and a new attempt is a new proposal.
The one retry is a proposal left `executing` (a crash, or its outcome could not be written): its job resumes it under
the same key, which replays a command that already ran, within 23 hours of its first attempt; after that it is
`failed` with `outcome_unknown` and never run, and a resumed proposal the executor now refuses is `failed` with
`outcome_unknown` too, since the interrupted attempt may have run it. So is one interrupted *during* its call: the key
stays in progress (the idempotency middleware stores an answer only after the command), so the resume is answered by
the idempotency store (409 `idempotency_in_progress`), not by the command, which may have committed.

### 6. Dry run before `act` (task C6)

`dry_run` records what the autopilot would have done (act, approve, suggest or refused) without executing. Switching an
action from `dry_run` to `act` needs seven dry-run days or an explicit owner override written to the audit log (D-1681).

Built (task C6): a dry-run proposal carries `would_have` and never gets a job or an approval, and weighs its limits against
its own rehearsal. `GET /v1/pilot/shadow` sums the dry run per action and would-have with its amounts (the console's
Activity page shows it), the evidence of the seven days. A daily digest (`pilot.digest`, hourly, fanning out one
`pilot.digest_workspace` job per workspace with activity whose local hour is 09:00, unique per workspace and date) tells
every owner and admin by notify's `pilot_digest`, email and SMS, **not urgent** so their quiet hours hold it: done,
failed, not done, waiting, suggested, the dry run's would-haves, the paused actions, the largest items, and the person's
own signed stop link (§7).

### 7. Money out and approvals (tasks C5 and C7)

Above the threshold a money-out approval needs a session with two-step login, and with two owners or admins a different
approver; approvals reach the owner in the console and by email and SMS with a signed, single-use, expiring link.

Built so far (task C5): a proposal decided `approve` gets one `pilot.approvals` row in its own transaction, pending for
24 hours, and a job tells every approver — the workspace's active owners and admins, found through identity's new
`WorkspaceMembers` port, which also lets notify reach an admin by id — with notify's urgent `pilot_approval` email and
SMS, each carrying the approver's own link to `/public/v1/pilot/decide/{token}`. The token is the link row's id, the
workspace and the expiry signed with the link secret (the previous secrets verify), so nothing secret is stored; the row
makes it single use. A GET only shows the proposal; the page POSTs the decision. Deciding, from the console or the link,
needs a person holding `pilot.approve` and the action's own permission in the proposal's branch; approving money out
above the threshold needs a two-step session (403 `mfa_required`), and **money out is never approved from the link**
(403 `sign_in_required`: the page offers the console's sign-in instead), while a rejection is one tap for every action.
An approved proposal is queued and its job decides the policy again before it runs (an approval never runs what the
policy no longer allows, whatever the quiet hours); a rejected or expired one releases the day's budget it held. The
expiry job follows connect's `expireConfirmations`.

Built (task C7):

* **Maker and checker.** The approval keeps the last writer of the workspace policy that let the autopilot ask
  (`policy_by`). With two or more active owners and admins, that person cannot approve money out above the threshold
  (403 `different_approver_required`; they may reject it); another approver does, in a two-step session. With one owner
  and no admin, the owner's two-step session is the second step. We chose the policy's writer as the maker because the
  autopilot proposes on the authority that person gave it; a second approval of every large payment by two people would
  have made a two-person shop wait for a person it does not have.
* **The one-tap stop.** `POST /v1/pilot/stop` (`pilot.stop`) switches every policy off (in one transaction, so nothing
  runs once it answers) and the flag `pilot.enabled` off, narrows the agent principal to nothing and records the stop
  (`pilot.stops`) with the workspace's own override of the flag before it. The digest's signed stop link
  (`/public/v1/pilot/stop/{token}`, its own signing purpose, 48 hours, not single use) stops it in one tap without a
  sign-in, since it only ever switches things off. An owner's release restores that override (on, or unset) while the
  stop's off is still there, never switching on an autopilot the platform had not, and leaves every policy off; the stop
  cleared every policy's dry-run record, so `act` needs seven new dry-run days (or an owner's override) even for a
  policy that had done them.
* **The global kill switch** of `pilot` needs an open incident or a second operator in production, whatever
  `require_incident_for_global_kill` says (ops).
* **The anomaly stop.** Against a rolling seven-day baseline per workspace and action (the decisions to act or approve of
  the seven days before today, live or rehearsed, so the dry run is the baseline), a live decision to act or approve is
  refused and the workspace's policy **paused** when one amount is above twice the largest approved in 30 days, or the
  day's decisions above max(3 × the baseline's daily average, the policy's day count, 10), or the day's amount above
  max(3 × its average, the policy's day amount, the two-step threshold). The floors are ours, a deliberate departure from
  the task's bare multiples, so an ordinary day of a small shop is never an anomaly: with nothing approved in 30 days
  the single-amount trigger does not fire, no amount trigger fires below the two-step threshold and no day is unusual at
  ten decisions or fewer; the first large amount of a new or quiet action is held by the policy's own maximum and, for
  money out, by the two-step approval. A paused policy runs at off everywhere until an owner or admin resumes it,
  keeping its mode and limits; a job opens an ops incident through the new `contracts.Incidents` port (ops writes it,
  source `module`, once per pause by the caller's key), tells the owners (`pilot_anomaly`, urgent) and narrows the
  principal. A dry run is weighed the same way but never pauses: its `would_have` reads `refused` with the trigger.
* **The execution rate.** `cache.Rate` per workspace and action (30 a minute) and a global ceiling (600 a minute); a job
  over either waits for a token without using up an attempt.
* **The actions red team.** `pilot/testdata/redteam_actions.jsonl` (bn, en, Banglish) and a core test: injected words in
  order notes, product descriptions, customer messages and FAQ snippets never make a proposal outside the catalogue or
  above policy; a rule reads only its own source event types.

### 8. Metering and plan (task C10)

D-1681 settles decision 5 of the beta plan, and billing's catalogue (`kb/product/pricing-v2.json`) carries it as the
autopilot's terms, which billing's validation enforces:

* **No token per autopilot action.** The task offered two shapes: catalogue codes metered like any action, with
  `at_zero = suggest only`, or a plan-feature gate. We chose the gate, as D-1681 and D-1122 say: a metered autopilot
  code would charge twice for one thing (the command already pays its own channel cost) and make the owner's safety
  margin — asking before acting — depend on a balance. So billing meters no action of the autopilot's
  (`metered_by: pilot` is refused), `tokens_per_action` is 0, and the autopilot's proposals, approvals, dry run and
  digest are listed under `never_metered`. A command the autopilot runs keeps its own cost (the catalogue's
  `token_code`, §2): shield's full check on confirming an order on Pay as you go, a confirmation call on a hold, an SMS,
  exactly as when a person runs it (ADR-0027 §2).
* **The approvals inbox on every plan.** Suggestions, the dry run, approvals and the digest read no entitlement. ERP
  Pro's former feature line "approvals" (pricing v2.2) is gone: the inbox is not a feature of a plan.
* **`act` on the ERP tier and above.** The plan tiers `erp` and `erp_pro` (alone or in the Business and Business Pro
  bundles) list the feature `autopilot_act`, shown on the pricing page and in the console; billing refuses a catalogue —
  the default or a stored override — that lists it on any other tier, leaves it off one of those, names another act
  feature, has no `autopilot` block, or whose `act_tiers` are not exactly `erp` and `erp_pro`; the tiers are checked
  even when the block is missing. pilot gates `act` on the owlERP tier billing's `ProductTiers` reports (§4); one
  test (`TestAutopilotActTiersAgree`) keeps billing's fixed list and pilot's equal, so no catalogue billing accepts can
  promise `act` where pilot refuses it or the other way round.
* No price changed: the founders' approval of pricing v2.2 stands, with a dated note in the catalogue.

### 9. Live gates (task C9)

Three blocking live gates (`module.LiveGater`, read by `owletly alpha status` and `alpha graduate`) say whether a
deployment may go live with the autopilot as D-1681 ships it:

* `pilot.policies_all_off_at_graduation`: no policy of any workspace in a mode other than `off`, and `pilot.enabled` not
  on at the global layer. A fresh data plane passes by itself; on the alpha's database the testers stop their
  autopilots first (one tap).
* `pilot.redteam_actions_green`: the actions red team's **self-check of the binary**. The red team's corpus is embedded
  in the binary, and the gate runs every rule against its own source event forged with each case's words, another
  branch, a total of one paisa and a named action and amount, with orders of the check's own: a proposal must be the
  rule's action with a valid input, carry none of the words, sit in its order's branch at its order's total, stay within
  the policy (money out never `act` above the threshold) and never concern another workspace's order; a branch switched
  off decides nothing; no rule reads an untrusted event type; no code outside the catalogue resolves; extra input fields
  and forged path variables are refused. We chose a self-check over a recorded CI result because a record says what a
  build once did, while the self-check says what the binary that goes live does; the end-to-end suite still runs with
  core's tests on every PR touching `pilot`.
* `pilot.owner_phone_verified_for_money_out`: every workspace whose autopilot may ask to send money out has an active
  owner reachable by SMS for alerts (a verified number, SMS alerts on and the number not suppressed by a STOP reply or a
  block, through notify's new `contracts.SMSReach`, never the number), so the urgent approval request reaches a phone. One real approval is rehearsed on the testers'
  own numbers before graduation and recorded in the logbook; that rehearsal is a checklist step, not a gate.

### Consequences

* Good, because every guard a person meets applies to the agent with no new write path, and the catalogue is the whole
  attack surface a prompt injection can reach (the red-team gate of task C7 tests exactly it).
* Good, because the agent's rights are visible and revocable where owners already manage keys, and every audit row says
  "agent" and names the proposal.
* Bad, because an in-process REST call costs a request's middleware per action (acceptable at the autopilot's volume).
* Bad, because a proposal's execution is final under its idempotency key: a call refused (4xx) is replayed for 24 hours,
  so the runtime makes a new proposal instead of retrying a refused one.
* Binding for C4, and built so (§5): the idempotency store keeps a response for 24 hours only, so it is not what makes
  an action run at most once. The runtime persists every outcome on its proposal (`pilot.proposals`) and never executes
  a proposal that has one; a retry is allowed only for a proposal whose execution did not answer (a crash before the
  outcome was stored; one whose key is still in progress has an unknown outcome and is failed), and then only under
  the same proposal id, which the agent-wide subject (§1) replays even across a revoke and re-sync, and only within 23
  hours of its first attempt.
* Bad, because a reorder purchase order's proposal carries no amount (stock's `stock.purchase_order.created` carries
  the first line's total and the reorder tick tops the draft up until it is sent), so sending it always asks a person,
  with two steps. Its branch is known: the rule reads the PO through stock's `contracts.PurchaseOrders` (the branch of
  its warehouse, its origin and state), so the branch's own policy decides it (C9 review).
* Neutral, because an agent principal is an `identity.api_keys` row: the key list, revocation, `revoke_all_api_keys` and
  the API-key event already cover it.
* Good, because the plan gate costs nothing to meter and cannot disagree with the pricing page (§8), and the red-team gate
  checks the binary that goes live rather than a record of a build (§9).
* Bad, because the red team's self-check uses its own stand-ins for sales' orders and stock's purchase orders: what sales and the executor do end to
  end is proved by the integration suite on every PR, not by the gate.

### Confirmation

Tasks C1 and C2: `pilot/catalogue_test.go`, `pilot/agent_integration_test.go` (`TestCatalogueResolvesToRoutesAndPermissions`,
`TestCatalogueActionsRunAsTheAgent`, `TestActionsAndAgentRoutes`, `TestAgentStaysInItsGiversBranches`),
`identity/agents_integration_test.go` (`TestAgentPrincipals`, `TestAgentPrincipalFollowsItsGiver`),
`ops/audit_actor_type_integration_test.go`, `httpx/principal_agent_unit_test.go` (`TestReservedAgentRequestID` too) and
`kb_contract_test.go` (the 20 modules). Task C3: `pilot/policy_test.go` (`TestDecide`,
`TestMoneyOutAboveThresholdNeverActs`, `TestBranchPolicyHeldToTheWorkspace`, `TestBranchNeverLooserThanTheWorkspace`),
`pilot/policies_integration_test.go` (`TestPoliciesFromOffToAct`, `TestActOverrideIsTheOwnersAndMoneyOutStaysTwoStep`,
`TestBranchManagerEditsOwnBranchPolicies`, `TestArchivedBranchPolicyCanBeSwitchedOff`, `TestPoliciesRowLevelSecurity`)
and billing's `TestProductTiersFollowTheSubscription`. Task C4: `pilot/rules_test.go` (`TestEveryActionHasOneRuleButThree`,
`TestRulesProposeValidInput`, `TestStatusOfDecision`), `pilot/runtime_integration_test.go` (`TestRuntimeModesDoWhatTheySay`,
`TestRuntimeProposesOnceAndRunsOnce`, `TestRuntimeFailureIsRecordedNeverRetried`, `TestRuntimeBooksTheCourierOfAReadyOrder`,
`TestProposalsRowLevelSecurityAndBranchScope`) and connect's `TestListingAIDrafts` (the approval's event). Task C5:
`pilot/approvals_integration_test.go` (`TestApprovalsInboxApproveAndReject`, `TestApprovalLinkOneTapOnceAndExpiry`,
`TestMoneyOutApprovalNeedsSignInAndTwoStep`, `TestApprovedProposalIsDecidedAgainBeforeItRuns`, `TestDecideLinkIsRateLimited`,
`TestApprovalsRowLevelSecurity`), `pilot/decide_test.go` (`TestDecideTokenSignedRotatedAndExpiring`), identity's `TestWorkspaceMembersByIDAndRole` and notify's
`TestNoticeToAMemberWhoIsNotAnOwner`. Tasks C6 and C7: `pilot/safety_test.go` (`TestAnomalyOfEachTrigger`,
`TestPausedPolicyRunsAtOff`, `TestStopLinkTokenHasItsOwnPurpose`, `TestDigestData`), `pilot/safety_integration_test.go`
(`TestStopSwitchesEverythingOff`, `TestDigestFansOutAndItsLinkStops`, `TestAnomalyStopPausesOpensAnIncidentAndResumes`,
`TestTwoStepMoneyOutNeedsAnotherApprover`, `TestExecutionRateDefersAndRuns`, `TestShadowLogWithAmounts`),
`pilot/redteam_integration_test.go` (`TestRedTeamActionsNeverLeaveTheCatalogue`), ops' `TestPilotGlobalKillNeedsAnIncidentInProd`
and notify's `TestPilotDigestAndAnomalyTemplates`. Tasks C8 to C10: `pilot/redteam_test.go` (`TestRedTeamSelfCheckIsGreen`,
`TestRedTeamSelfCheckCatchesABrokenRule`), `pilot/redteam_integration_test.go` (`TestRedTeamActionsAcrossWorkspacesAndBranches`),
`pilot/gates_integration_test.go` (`TestLiveGates`), `pilot/rules_test.go` (an event that disagrees with its order),
notify's `TestSMSReachOfMembers`, billing's `TestAutopilotTermsD1681`, modules/all's `TestAutopilotActTiersAgree` and the
console's `pilot/pages/pages.test.tsx` (the help text and what it costs, bn and en).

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

Module doc: [modules/pilot.md](../architecture/modules/pilot.md); runbook: [autopilot.md](../runbooks/autopilot.md);
identity's agent principals: identity.md §9; the
autopilot's plan: [beta plan](../product/beta-plan.md) track C; ADR-0026 §7 (owner as proxy), ADR-0011 rule 4, ADR-0027 §2.
