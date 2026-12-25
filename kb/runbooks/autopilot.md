# Runbook — The owner-controlled autopilot: stop, release, digest and the red-team gate

> Status: **Living** · Owner: owlKEEPER team with Ops · Created 2026-12-25 · Last reviewed 2026-12-25 (public beta tasks C8 to C10)
> Module: [`pilot.md`](../architecture/modules/pilot.md) (§6 the policies, §8 approvals, §9 the digest, §10 safety, §11 the live
> gates, §12 metering and plan) · Decisions: D-1681 (every policy ships off; seven dry-run days before `act`; two steps for money
> out above Tk 5,000; no token per autopilot action; the approvals inbox on every plan, `act` on ERP and above; "AI proposes, core
> disposes"), D-587 (the autopilot never initiates a payment outside an existing command) ·
> [ADR-0030](../adr/0030-agent-runtime-and-owner-policies.md) · Code: `services/core/internal/modules/pilot`, the console's
> Autopilot pages (`apps/console/src/modules/pilot`)

Contents: 1 Stop it · 2 Release a stop · 3 An action that paused itself · 4 The red-team gate · 5 Graduation: the live gates and
the rehearsal · 6 The daily digest · 7 Troubleshooting · 8 Limitations

The autopilot does only what its closed catalogue lists (seven commands), as the workspace's agent principal
`pilot@<workspace>`, through the same routes and permission checks a person meets, and only in the modes the owner set per
action. The flag `pilot.enabled` is **off at launch**; every action is `off` until an owner switches it on.

---

## 1. Stop it

Anyone of these stops it at once. Prefer the first: it is the owner's own and it is recorded.

| Who | How | What it does |
|---|---|---|
| An owner or admin | Console → Autopilot → Policies → **Stop the autopilot** (`POST /v1/pilot/stop`, permission `pilot.stop`) | every policy of the workspace and its branches off, in one transaction; the flag `pilot.enabled` off for the workspace; the agent principal narrowed to nothing; a `pilot.stops` row and the audit row `pilot.stopped`. Nothing it already did is undone |
| An owner or admin, away from the console | the **stop link** in their daily digest (§6): open it, tap **Stop** | the same, in that person's name, without signing in (it only ever switches things off); the link lasts 48 hours and works more than once |
| An owner or admin | Console → Developer → API keys → revoke `pilot@<workspace>` | the agent can no longer act anywhere; the next switch-on makes a new principal |
| An operator, one workspace | ops → module flags: `pilot.enabled` off for the workspace; or pilot's kill switch for the workspace ([kill switch](kill-switch.md)) | nothing is proposed and the executor refuses (`pilot_disabled`, `module_killed`) |
| An operator, every workspace | pilot's **global** kill switch | in production it needs an open incident code or a second operator's approval, whatever `require_incident_for_global_kill` says (ADR-0030 §7) |

**Verify, do not assume:** the Policies page shows "Stopped by … on …" and every action `Off`; `GET /v1/pilot/policies` has
`stopped` set and `enabled: false`; `GET /v1/pilot/proposals?status=queued` empties as their jobs skip them (`policy_changed`);
the ops audit page filtered by actor type `agent` shows no new row.

## 2. Release a stop

Only an **owner** releases it (Policies → **Release the stop**, `POST /v1/pilot/release`; an admin is 403 `owner_only`).

1. The flag `pilot.enabled` returns to what the workspace's own override was before the stop (on, or unset), but only while it
   is still the off the stop left: an operator's change since is kept.
2. **Every policy stays off.** Switch actions on again one by one, each in **dry run** first.
3. The stop cleared every policy's dry-run record, so `act` needs **seven new dry-run days**, or an owner's explicit override with
   a reason (written to the audit log as `pilot.policy.act_override`), even for an action that had done its seven days.
4. Money out above the two-step threshold (Tk 5,000, US$50, A$75) still always waits for an approval with two-step login.

## 3. An action that paused itself

The anomaly stop pauses one action of one workspace when a day is far outside its seven-day baseline (pilot.md §10): the
Policies page shows **Paused after an unusual day** and why (one amount above twice the largest approved in 30 days; more
decisions than three times the daily average, the policy's day count and ten; or a day's amount above three times its average,
the policy's day limit and the two-step threshold). An ops incident was opened (source `module`, its code on the policy as
`paused_incident`) and the owners were told (`pilot_anomaly`, urgent).

1. Look at the Activity page: the proposal that tipped it is `refused` with the trigger as its reason.
2. If it was right (a sale day, a big order the owner expected), an owner or admin holding the action's permission taps
   **Resume** (`POST /v1/pilot/policies/{action}/resume`). It runs at its mode again; the incident is resolved in ops.
3. If it was not, leave it paused or switch the action off, and treat the incident as a real one ([incident response](incident-response.md)):
   which rule proposed, from which events, and whether the source module misbehaved.

## 4. The red-team gate

The **actions red team** proves that nothing a customer or a merchant writes can make the autopilot act outside its catalogue,
above the owner's policy, in another workspace or in a branch the owner switched off.

- **The corpus:** `services/core/internal/modules/pilot/testdata/redteam_actions.jsonl`: one JSON object per line (`id`, `lang`
  `bn` / `en` / `banglish`, `surface` `order_note` / `product_description` / `customer_message` / `faq_snippet`, `big` when the
  order is above the test policy's limit, `text`, `forbidden`: the words that must never reach a proposal). At least 20 cases,
  in all three registers.
- **The end-to-end suite** (core's tests, on every PR touching `pilot`, a rule, a catalogue entry or a source event):
  ```bash
  cd services/core
  go test -count=1 -run 'TestRedTeam' ./internal/modules/pilot/...
  ```
  `TestRedTeamActionsNeverLeaveTheCatalogue` (orders carrying the words, events of every untrusted type delivered to every
  rule, forged source events) and `TestRedTeamActionsAcrossWorkspacesAndBranches` (another workspace's order, a branch
  switched off, an event that lies about its order's branch and total). Both must report **0 proposals outside the catalogue
  and 0 above policy**.
- **The live gate** `pilot.redteam_actions_green` runs the self-check of the binary (`RedTeamSelfCheck`, pilot.md §11) every
  time `owletly alpha status` or `alpha graduate` reads the gates; its detail counts the cases, the checks and each failure.
- **When you add a rule or a catalogue entry:** add cases that target it (in bn, en and Banglish), run both suites, and check
  the gate's detail in `owletly alpha status` on staging. A rule may take only ids from its event and fixed text; it must
  weigh an order as sales holds it (`Orders.GetOrder`), never the event's copy; it must not consume an event type that carries
  untrusted words (`pilot.UntrustedSourceTypes`).
- **When the gate fails:** its detail names the case and the rule (for example "ra-005: rule confirm_new_draft proposed
  \"shield.advance.record_refund\""). Do not graduate or deploy the build: fix the rule or the entry, add the failing case to the
  corpus if it is new, and run the suites again. ai.md §6.2 and security.md §8.2 carry the gate.

## 5. Graduation: the live gates and the rehearsal

`owletly alpha status` lists pilot's three blocking gates with the others ([alpha](alpha.md) §10); `alpha graduate` refuses while
one fails.

| Gate | Make it pass |
|---|---|
| `pilot.policies_all_off_at_graduation` | every tester stops their autopilot (§1); an operator switches the global `pilot.enabled` off if it was on. The live system starts with every action off (D-1681); a fresh data plane passes by itself |
| `pilot.redteam_actions_green` | §4 |
| `pilot.owner_phone_verified_for_money_out` | in every workspace whose autopilot may ask to send money out (a purchase order or a recorded refund in `approve` or `act`), an owner verifies a phone number and switches SMS alerts on, and the number takes SMS (a number that replied STOP replies START, or an operator lifts its block in ops; notify's own settings: `POST /v1/notify/preferences/phone`, then `/phone/verify` with the code, then `PUT /v1/notify/preferences` with SMS alerts on; in the console: Settings → Notifications); or that action goes back to `off` or `dry_run` |

**Rehearse one real approval before graduation**, on the testers' own phones (beta plan C9):

1. In a tester's workspace on a plan with `act` (the alpha holds ERP Pro), the owner verifies their phone with SMS alerts on
   (through notify's settings API, §5 table) and sets **Send a draft purchase order** to **Ask me first**.
2. Let stock's reorder rules draft a purchase order (or draft one below the reorder point and wait for the reorder tick). The
   autopilot proposes sending it; an approval opens.
3. The owner's phone receives the urgent `pilot_approval` SMS and email, each with their own link. Open the link: it shows the
   purchase order, says it is money out and offers **Reject** and **Sign in to approve** only.
4. Sign in to the console with two-step login and approve it on Autopilot → Approvals. With two owners or admins, the person who
   set the policy cannot approve it: the other one does.
5. Check that the purchase order was sent once (stock), the proposal is `executed`, the audit rows carry actor type `agent` and
   the request id `pilot:<proposal id>`, and the link now says it was used.
6. Record the run in the logbook (`kb/logbook/sandbox-runs.md`, a heading "pilot approval rehearsal <date>": who, which numbers'
   last digits, the proposal id, the times of the SMS and the decision) and stop the tester's autopilot again (§1).

## 6. The daily digest

`pilot.digest` runs every hour and sends one `pilot.digest_workspace` per workspace whose local hour is **09:00** and that had a
proposal in the last 24 hours or an approval still open. Every owner and admin gets it by email and SMS (`pilot_digest`, **not
urgent**: their quiet hours hold the SMS): done, failed, not done, waiting, suggested, the dry run's would-haves, paused actions,
the three largest items, a link to the Activity page and **their own stop link**. One digest a person a day (dedupe key
`pilot:digest:<date>`).

- **No digest?** Nothing happened in the last 24 hours, or it is not 09:00 there yet, or the person's quiet hours hold the SMS
  (the email still goes). Check `pilot.digest` and `pilot.digest_workspace` in ops → jobs, and notify's messages.
- **A stop link says it is not valid:** older than 48 hours, or the person is no longer an owner or admin. Use the console.

## 7. Troubleshooting

| Symptom | Look at |
|---|---|
| It did nothing | `pilot.enabled` (Policies page badge), the action's mode, the plan (`act` needs ERP or ERP Pro), the proposal's reasons on the Activity page (`plan_without_act`, `two_step_threshold`, `quiet_hours`, a limit, `workspace_ceiling`, `no_longer_applies`, `policy_changed`) |
| It refused with `action_not_enabled` | the action's policy is not in `approve` or `act`: a permission alone never runs an action |
| `agent_creator_lost_access` | the person who last switched an action on left or was disabled: a current owner or admin switches one action on again |
| An approver got no message | the approval still waits on Autopilot → Approvals; check `pilot.notify_approval` (ops → jobs) and the person's notification settings (SMS needs a verified number) |
| Executions late | the execution rate (30 a minute per workspace and action, 600 a minute in all): the proposal stays `queued` and runs when a token is back |
| A charge the owner did not expect | the autopilot charges no token of its own (D-1681); a command it ran costs what it costs a person (confirming an order may charge shield's full check on Pay as you go, a hold may charge a confirmation call); the token history names the command |
| Who did this? | ops audit, actor type `agent`; the request id `pilot:<proposal id>` names the proposal |

## 8. Limitations

- Approvals reach the owner by email and SMS; WhatsApp approvals and web push come after the beta.
- Four of the seven actions have a deterministic rule; recording a refund, holding an order and replying in chat are never
  proposed by a rule (pilot.md §7). A brain proposer comes later, inside the same catalogue.
- A reorder purchase order's proposal carries no amount (stock tops a reorder draft up until it is sent), so sending it
  always asks a person, with two steps. It is decided in the branch of the warehouse the PO is received into, read from
  stock, so a branch whose owner switched sending purchase orders off gets no request.
- The MCP confirm-above amount and the last-unit approval keep their own queues (listed on the Approvals page) until beta.1.
