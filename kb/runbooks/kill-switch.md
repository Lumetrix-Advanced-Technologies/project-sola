# Runbook — Kill switches

> Status: **Living** · Owner: Ops · Created 2026-11-18 · Design: [ADR-0014](../adr/0014-manifest-driven-ops-control-plane.md),
> D-059, contract §11 · Flow: [`../architecture/overview.md`](../architecture/overview.md) §6.4
> Storage: `platform.kill_switches` (a row exists **only while** a switch is engaged)

A kill switch is the fast, reversible way to **stop a misbehaving module without a deploy**. It is the tool for
"this is hurting merchants right now and I need it to stop while I find out why".

Contents: 1 When to use it · 2 What it does and does not do · 3 Engage · 4 Verify · 5 Release ·
6 Per-module consequences · 7 Break-glass (ops console down) · 8 Limitations and open questions

---

## 1. When to use it

| Situation | Use a kill switch? | Scope |
|---|---|---|
| closer sends wrong prices/stock, or loops on a customer | **Yes** — `closer` | global; per-tenant if one merchant's configuration is the cause |
| shield is mass-flagging good customers (bad settings or telemetry bug) | **Yes** — `shield`, **after** trying to revert the settings change | global or tenant; orders go to manual review, never auto-cancel |
| books posts wrong entries | **Yes** — `books` posting stops, events queue | global |
| One tenant is abusing the API or its module configuration is broken | **Yes** | per-tenant |
| A provider outage (courier, wallet, Meta) | Usually **no** — jobs retry with backoff; use a per-tenant switch only if retries cause harm (spam, double calls) | tenant |
| The whole platform is down | **No** — kill switches reduce service; fix the platform | – |
| A bug in one feature | Prefer a **feature flag** (`ops` → Flags), which is narrower | flag |
| `identity` or `ops` | **Never** — you would lock operators out of the tool that releases the switch | – |

Rule of thumb: the narrowest tool that stops the harm — flag → tenant switch → global switch. Global kill switches
outside an active incident need a second person's approval (security.md §3.5).

Payment providers have their own narrow switches, **per-provider kill flags** (`payments.provider.<name>.enabled`, `billing.provider.<name>.enabled`; [`payments.md`](payments.md) §8). When bKash or Nagad rejects Owletly, killing that wallet is paired with the dormant Bangladesh card contingency switches: the one-page panel and the procedure are [`payments.md`](payments.md) §3.3.

## 2. What it does and does not do

Engaging a switch (per D-059):

| Surface | Effect while engaged |
|---|---|
| `/v1/<module>/…` and `/public/v1/<module>/…` | `503` `application/problem+json`, `code = module_killed` |
| `/hooks/<module>/…` (provider webhooks) | **Still verifies signatures and persists the payload** and acknowledges, so providers (Meta in particular) do not disable the subscription; **processing is deferred** until release |
| Event consumers of the module | paused; events stay in JetStream/outbox and drain on release (inbox dedupes) |
| Jobs of the module | workers skip its kinds; jobs stay `pending` |
| `Starter` background loops | stopped (context cancelled), restarted on release |
| Other modules | keep running |
| Data | untouched; nothing is deleted or rolled back |
| Audit and events | `platform.audit_log` entry, `ops.kill_switch.engaged` / `.released` events |

It does **not**: fix anything, drain or discard queues, cancel in-flight provider calls, or change what other modules
already did. See §8 for the open question on cross-module port calls.

## 3. Engage

Ops console → **Modules** → *module* → **Kill switch** → choose scope → reason → **Engage**. Requires a platform
admin (`pa = true`). The reason must say *why* and link the incident: `INC-0007: closer quoting wrong price`.

API equivalent (platform admin token): `POST /ops/v1/modules/{id}/kill-switch` with `{ "reason": "...", "tenant_id": null | "<uuid>" }`
(omit `tenant_id` for global; confirm the exact body in the OpenAPI of your build).

Then, immediately:

1. Open or update the incident ([`incident-response.md`](incident-response.md)); note the switch and time in the timeline.
2. Tell the merchants affected what they will notice (§6).
3. Start the clock for a decision: re-evaluate every 30 minutes.

## 4. Verify (do not assume)

| Check | How | Expected |
|---|---|---|
| API blocked | `curl -i -H "Authorization: Bearer <tenant token>" localhost:8080/v1/<module>/<any route>` | `503`, body `code: module_killed` |
| Every replica agrees | repeat against each API replica, or watch the guard metric | all `503` within the cache TTL (seconds) |
| Webhooks still acknowledged | send a signed test webhook (or watch the provider dashboard) | `200`, payload persisted |
| Consumers paused | Ops → Outbox → consumers; JetStream pending for `<module>__*` grows | paused, no handler errors |
| Jobs paused | Ops → Jobs: kinds of the module `pending` rising, none `running` | as described |
| Audit | `SELECT * FROM platform.audit_log WHERE action LIKE '%kill%' ORDER BY at DESC LIMIT 5` | the engage entry with your name |
| State | `SELECT module_id, tenant_id, reason, engaged_by, engaged_at FROM platform.kill_switches;` | the row |

## 5. Release

1. Mitigation is deployed or the cause removed, and someone other than the author has looked at it.
2. Ops console → **Release** (or `DELETE /ops/v1/modules/{id}/kill-switch`, same scope). The row is deleted, an audit
   entry is written and `ops.kill_switch.released` is published.
3. **Expect a burst:** consumers drain the backlog, jobs resume, webhooks persisted during the switch are
   processed. Watch relay lag, dead letters and job failures for 15 minutes ([`outbox-and-events.md`](outbox-and-events.md), [`jobs.md`](jobs.md)).
4. Check business invariants for the module (§6 "after release" column).
5. Update the incident to `monitoring`, then `resolved` after the agreed stable window.

## 6. Per-module consequences

Behaviour is the design intent (D-059); each module's own doc (`architecture/modules/<id>.md` §9) is authoritative
once written. Tell merchants in plain language.

| Module | What merchants and customers notice | After release, check |
|---|---|---|
| `closer` | No automated replies; messages and comments are still saved; humans can answer from the inbox | Backlog of inbound messages is processed in order of arrival; no duplicate replies (replies are idempotent per message id); conversations past the 24-hour window are flagged |
| `shield` | New orders are **not assessed**; they wait in `pending_verification` for manual approval in the console; no calls, advance-fee requests or parcel bookings run; **nothing is auto-cancelled** | Orders assessed once, in order; no double advance-fee requests; courier parcels booked once per order |
| `books` | No new invoices or postings; sales continue; events queue | Postings caught up exactly once (idempotency key `(source_module, source_ref)`); trial balance zero; no `posting.rejected` |
| `stock` | Reservations fail → orders cannot be confirmed; catalogue reads blocked | Reserved quantities vs open orders reconcile; expired reservations released |
| `sales` | Orders cannot be created or moved; **severe** — prefer fixing forward | Order statuses against courier states; no stuck `draft`s |
| `checkout` | Public checkout pages show a maintenance state; links in flight stay valid until `expires_at` | Links issued before the switch still verify; submissions made during the window are not lost (customers retry) |
| `live` | Comment ingestion persisted but no stock locks or private replies; running sessions go silent | Locks created exactly once; expired locks released; late comments are not replayed into stale sessions without review |
| `payments` | Shoppers cannot start an online payment (the order stays payable later by retry, or by cash on delivery where the store allows it; started payments finish after release); refunds and Payments screens answer 503; **provider hooks answer 503** so Stripe retries (bKash callbacks are re-pulled by the reconcile job after release). Money already moved at the provider is not lost | Open attempts are pulled and settle once; no attempt both `captured` and `expired`; refunds not duplicated (original idempotency keys); `payments_amount_mismatch_total` flat; clearing accounts net out. Prefer the **provider kill flag** for a provider problem ([`payments.md`](payments.md) §8) |
| `billing` | The merchant's Plan & billing screens and the hourly dunning sweep stop (paused, not dead-lettered); **no new suspensions**; the public pay link and provider hooks answer 503 until release | The sweep catches up without double reminders (dunning steps are unique per tenant); suspended workspaces that paid meanwhile are lifted. Prefer the flag `billing.suspend_on_nonpayment` when the aim is only to stop suspensions ([`payments.md`](payments.md) §10) |
| `crm`, `pulse`, `try`, `play` | Feature unavailable; low business impact | Counts catch up |
| `identity`, `ops` | **Do not kill** | – |

`billing` is platform tier like `identity` and `ops` but, unlike them, **can** be killed: ops guards only `identity` and `ops`. Killing it does not suspend or reactivate anyone.

## 7. Break-glass (ops console unavailable)

Only when the ops API/UI cannot be reached and harm is ongoing. Use a named, time-boxed break-glass database
account via the bastion; two people on the call.

```sql
-- global switch (tenant_id NULL); id has no default, so supply one
INSERT INTO platform.kill_switches (id, module_id, tenant_id, reason, engaged_by)
VALUES (gen_random_uuid(), 'closer', NULL, 'INC-0007: break-glass — ops console down', 'break-glass:<name>');

INSERT INTO platform.audit_log (id, tenant_id, actor_type, actor_name, action, resource, resource_id, after, at)
VALUES (gen_random_uuid(), NULL, 'platform_admin', 'break-glass:<name>', 'ops.kill_switch.engaged',
        'module', 'closer', '{"scope":"global","reason":"INC-0007"}', now());
```

API replicas pick the row up when their guard cache refreshes (short TTL poll). Release by deleting the row and
writing the audit entry. **Record every break-glass statement in the incident timeline**, and replace the manual
audit with the proper `ops.kill_switch.*` event path afterwards (Platform action item if the console was the
problem).

## 8. Limitations and open questions

| Item | Status |
|---|---|
| **Cross-module port calls.** Other modules call a killed module's ports in-process (`contracts.*`); the contract says the guard blocks HTTP, consumers and jobs but is silent on ports. Recommendation: mutating port methods of a killed module return `module_killed`, read methods keep working | Open — Platform to decide and document in ADR-0014's next revision |
| Guard cache TTL is not stated in the contract; propagation is "seconds" | Since 2026-12-07 every owletly-core process announces kill switches, module enablement, flags and settings to the others over NATS (`internal/platform/cachesync`): the api and the worker drop their cached copy at once. Without NATS (or a lost announcement) the TTLs bound it: guard 5 s, flags and settings 10 s |
| Webhook persistence during a switch assumes the module's `Hooks` handler stays mounted | Module teams must test it (module doc §9) |
| Tenant-scoped switch on a module that has global cross-tenant tables (shield network ledger) stops the tenant's contributions and reads only | Document in `shield.md` |
| Break-glass SQL bypasses application validation | Keep it to the two statements above |
