# Runbook — Incident response

> Status: **Living** · Owner: Ops · Created 2026-11-18 · Severity matrix and examples:
> [`../logbook/incidents/README.md`](../logbook/incidents/README.md) · Postmortem template: [`../logbook/incidents/TEMPLATE.md`](../logbook/incidents/TEMPLATE.md)
> Tooling: ops console incidents (`/ops/v1/incidents`, table `platform.incidents`, codes `INC-NNNN`) · Who is on duty, the
> escalation chain, the status page and the game day: [on call](on-call.md) (beta E12, D-1692)

Contents: 1 Principles · 2 Roles · 3 Severity and response times · 4 The first 15 minutes · 5 Working the incident ·
6 Communication · 7 Tools in the ops console · 8 Special cases · 9 Closing · 10 Rehearsal

---

## 1. Principles

1. **Stop the harm first, understand later.** Mitigate (revert, flag off, kill switch, scale) before root-causing.
2. **One incident commander.** Someone decides; everyone else informs the decision.
3. **Write it down as you go.** The timeline is the incident's memory and tomorrow's postmortem.
4. **Prefer reversible actions.** Revert, flag, kill switch, retry; avoid data edits. Ledger corrections are reversals.
5. **Communicate on a schedule**, even when there is nothing new.
6. **Blameless.** We fix systems, not people.

## 2. Roles

| Role | Responsibility | Who ([on call §2](on-call.md#2-the-rota) names the primary, the backup and the sponsor per week) |
|---|---|---|
| **Incident commander (IC)** | Owns classification, decisions, delegation, the timeline and the end of the incident. Does **not** debug. | Ops lead, or the first senior engineer who acknowledges |
| **Operations lead / responder** | Hands on keyboard: diagnoses, applies mitigations, reports findings to the IC every few minutes | On-call engineer; module owner for the affected module |
| **Communications lead** | Merchant and internal updates; status note wording in Bengali and English | Ops/support; the IC for SEV3 |
| **Scribe** | Records the timeline (the ops console incident `timeline`) | Any available person; the IC if alone |
| **Security lead** | Takes over for any suspected breach or secret compromise (evidence preservation, legal clocks) | Architecture/Security owner |
| **Executive sponsor** | Informed on SEV1; approves customer-facing commitments, money decisions and regulator contact | A founder |

One person may hold several roles in a small incident; **never** merge IC and the main responder in a SEV1.

## 3. Severity and response times

Full matrix with Owletly examples: [incident README §2–3](../logbook/incidents/README.md). Summary of the commitments:

| Sev | Acknowledge | Merchant/status update cadence | Who is engaged | Postmortem |
|---|---|---|---|---|
| **SEV1** | 15 min | every 30 min | on-call + engineering lead + ops lead; founders within 30 min | mandatory, ≤ 5 business days |
| **SEV2** | 30 min | every 60 min | on-call + module owner | mandatory, ≤ 5 business days |
| **SEV3** | 4 business hours | at resolution | module owner | optional |
| **SEV4** | next business day | – | ticket | no |

Merchants sell most in the **evening and during campaign/festival peaks**; treat checkout, closer and live as
higher priority in those windows, and freeze risky deploys before Eid, Pohela Boishakh, 11.11 and similar events.

## 4. The first 15 minutes

| Minute | Action |
|---|---|
| 0–2 | **Acknowledge** the alert or report. For an alert that is a **silence with your name** on the alert's name (Alertmanager UI or `amtool silence add`; it stops the escalation to the backup and the sponsor, [on call §4](on-call.md#4-the-critical-escalation-chain)). Say in the incident channel: "I am IC for this." |
| 2–5 | **Open the incident** in the ops console: title in plain words (what merchants see), severity (round **up** when unsure), module(s). The console allocates `INC-NNNN`. Post the code. |
| 5–8 | **Assess impact:** which tenants, which flows (checkout? replies? posting? calls?), since when, is money or personal data involved? Check: ops dashboards, error rate and latency, relay lag, jobs, dead letters, provider status pages, last deploys and settings/flag changes (`platform.audit_log`, newest first). |
| 8–12 | **Mitigate:** the cheapest reversible lever first — revert the last deploy or settings change, switch the flag off, engage the narrowest kill switch ([`kill-switch.md`](kill-switch.md)), scale workers, fail over. Do not wait for the root cause. |
| 12–15 | **First merchant/internal update** (§6). Set the next-update time. Page the right people if not yet engaged. |

If the situation could involve **personal data exposure or a cross-tenant read**, stop and hand to the Security lead
immediately: preserve logs, do not "clean up", restrict access, and do not notify outside parties until the
Security lead and counsel agree the wording.

## 5. Working the incident

* The IC polls every ~10 minutes: *What do we know? What are we doing? What do we need? What is the next update?*
* Keep **one** thread of decisions; side investigations report back to the IC.
* Record every **action** with a time and the person: commands, settings changed, replays, kill switches, rollbacks.
* **Decision aids**

| Question | Guidance |
|---|---|
| Revert or fix forward? | Revert when the cause is a recent change and revert is safe (compatible migrations, [`migrations.md`](migrations.md)); otherwise fix forward behind a flag |
| Kill switch or flag? | Narrowest first (flag → tenant switch → global switch) |
| Pause consumers or scale them? | Scale if healthy-but-slow; pause (kill switch) if the handler is doing wrong things |
| Replay dead letters now? | Only after the cause is fixed and one event replays cleanly ([`outbox-and-events.md`](outbox-and-events.md) §5) |
| Edit data? | Avoid. Use audited ops actions; ledger = reversal entries only (ADR-0008) |
| Escalate severity? | Yes when impact widens, money/data is involved, or mitigation is not working after 30 minutes |
| Declare resolved? | Only when the metric that defined the incident is back to normal for the agreed window (30–60 min) and backlogs are drained |

* **Money questions** (refunds, goodwill, SLA credits) are the executive sponsor's call.
* **Do not guess in public.** State what is known, what is not, and when the next update comes.

## 6. Communication

**Cadence:** per §3. **Channels:** an internal incident channel (single source); merchant notification via the
console banner and the merchant WhatsApp/Messenger channel in Bengali and English; the public status page
`https://status.<domain>` ([on call §5](on-call.md#5-the-status-page-statusdomain)): `deploy/prod/status/notice.sh set
"<title>" "<text>"` at minute 12-15 at the latest, updated at the cadence above, `clear` at resolution.

Template (copy, fill, send in both languages):

```
[SEV2] closer: automated replies delayed  —  INC-0042
Status: investigating | identified | monitoring | resolved      Updated: 14:35 +06:00
What you may notice: automated replies are slow or missing for some pages. Messages are saved.
What we are doing: we have switched automated replies to manual handling for affected shops and are fixing the cause.
What you can do: reply from the inbox in the console. Orders are not affected.
Next update by: 15:05 +06:00
```

Bengali (adapt to the incident):
`আমরা একটি সমস্যা নিয়ে কাজ করছি। আপনার মেসেজ সংরক্ষিত আছে; অটো-রিপ্লাই দেরিতে যেতে পারে। পরবর্তী আপডেট ১৫:০৫ এর মধ্যে।`

Rules: no blame, no speculation, no internal jargon, no customer data; commit only to what the IC and sponsor have agreed.

## 7. Tools in the ops console

| Need | Where | Notes |
|---|---|---|
| Open/update/resolve an incident | Ops → Incidents (`GET/POST/PATCH /ops/v1/incidents`) | statuses `investigating → identified → monitoring → resolved`; add timeline notes with each step |
| System health | Ops → System (`GET /ops/v1/system`) | versions, uptime, database, NATS, Redis, brain, integrations mode |
| Module health, settings, flags, actions | Ops → Modules | settings changes are audited and reversible; actions marked *dangerous* require confirmation |
| Kill switch | Ops → Modules → module → Kill switch | [`kill-switch.md`](kill-switch.md) |
| Outbox, events, dead letters | Ops → Outbox / Events | [`outbox-and-events.md`](outbox-and-events.md) |
| Jobs | Ops → Jobs | [`jobs.md`](jobs.md) |
| What changed recently? | Ops → Audit (`GET /ops/v1/audit`) | filter by time, module, actor; correlate with deploys |
| Runbooks and KB | Ops → Knowledge base (`GET /ops/v1/kb`) | this documentation, read-only |
| Metrics | Ops → Metrics (`GET /ops/v1/metrics/summary`), Prometheus/Grafana | error rate, latency, lag, queues |

If the ops console itself is down, use the break-glass CLI/SQL in [`kill-switch.md`](kill-switch.md) §7 and
`owletly outbox` / `owletly jobs` subcommands (confirm with `--help`).

## 8. Special cases

| Case | Handling |
|---|---|
| **Ledger imbalance or wrong postings** | SEV1. Kill-switch `books` posting, freeze period close, snapshot the tables, find the first bad entry via `source_module/source_ref`, correct **only by reversal** and re-posting. Reconcile trial balance. |
| **Cross-tenant read / PII exposure** | Security lead leads. Contain (revoke credentials, kill-switch the module), preserve evidence, scope (which tenants, which fields, how long), decide notification with counsel (obligations under the Bangladesh data-protection law to be confirmed — security.md §6.5), rotate secrets. At least SEV2. |
| **Meta webhook ingestion failing** | Keep acknowledging with `200` and persist raw payloads; if Meta disabled the subscription, re-subscribe; replay from persisted payloads. |
| **Mass false-positive fraud decisions** | Revert shield settings (audited history), set `new_customer_policy = auto`, kill-switch shield only if still harmful; re-assess affected orders; contact affected merchants; check for the cause class (settings push, telemetry outage, pepper rotation). |
| **LLM misbehaviour (wrong prices, prompt injection)** | Flag to force deterministic mode; kill-switch `closer` automated replies; review conversations; add the case to the evaluation set (ai.md §6). |
| **Secret leaked (JWT, pepper, link secret, provider keys)** | SEV2. JWT: `deploy/prod/secrets/secrets.sh rotate jwt`, restart core-api and core-worker (new tokens carry the new `kid`; the leaked key keeps verifying for the 12 h overlap — on a confirmed leak skip the overlap: `secrets.sh retire jwt` straight after the rotate, every session re-logs in). Pepper: `secrets.sh rotate pepper`, restart, ops action `crm.rewrap_pepper` until `remaining` is 0, `secrets.sh retire pepper` ([accounts-and-secrets](accounts-and-secrets.md) §5 on what the network ledger loses). Link secret: the old value to `OWLETLY_LINK_SECRET_PREVIOUS`. Provider keys: revoke at the provider first. Then `secrets.sh encrypt` and commit, the new values into Bitwarden, review access logs, check Git history and CI logs. |
| **Provider outage** | Confirm on the provider's status page, rely on retries, communicate ETA; use a per-tenant switch only if retries cause harm. |
| **Database failover/restore** | Follow the managed-service procedure; after recovery verify `schema_migrations`, outbox drain, jobs, and data written in the last minutes (RPO ≤ 5 min). |
| **Production server lost or unreachable** (self-managed stack, ADR-0026) | SEV1. Two people decide. **Fence the old server first** (stop its stack or power it off at the provider), then on the warm standby `deploy/prod/standby/standby.sh promote --confirm`, change the DNS records it prints (TTL 300 s), `setup.sh watch`, tell merchants (§6): [backups](backups.md) §8. Lost: at most the last 15 minutes of an active database. Then build a new standby (backups §7). A wrong migration or a bulk delete with the server intact is a restore to the second before it instead: backups §6.2. |

## 9. Closing

1. Resolve the incident in the console (status `resolved`) once stable; release kill switches ([`kill-switch.md`](kill-switch.md) §5).
2. Send the resolution note to merchants.
3. **Log every bug** found in [`../logbook/bugs.md`](../logbook/bugs.md) and link it to the incident.
4. SEV1/SEV2: create `logbook/incidents/INC-NNNN-slug.md` from [`TEMPLATE.md`](../logbook/incidents/TEMPLATE.md), add the row to the
   incident index, schedule the review within 5 business days. Timelines in **Asia/Dhaka (+06:00)** (D-053).
5. Create action items with owners and dates; significant decisions go to the decision log (and an ADR if they change the contract).
6. Update the runbooks that did not help.

## 10. Rehearsal

Run a **game day** each quarter and before each major launch (festival season): pick a scenario from the incident
README (for example "Meta webhook backlog" or "dead letters in books consumers"), run it against staging with
simulators ([`integrations-simulator.md`](integrations-simulator.md) §8), time acknowledgement, mitigation and communication, then
record what the runbooks lacked. New engineers shadow one game day before joining the on-call rotation.

The **scripted game day** (beta E12) plays the two SEV1 scenarios that exercise this runbook's clock on the
workstation rehearsal stack: `deploy/prod/rehearse.sh gameday` — an acknowledged critical alert that escalates to
nobody, and an unacknowledged one that reaches the backup and the sponsor while the status page shows the outage —
and records every timing ([on call §6](on-call.md#6-the-game-day)). Run it too whenever the escalation addresses or
delays change.
