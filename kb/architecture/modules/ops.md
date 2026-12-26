# ops — Owletly ops module (control plane backend)

> Status: Living · Owner: ops team · Created 2026-11-21 · Last reviewed 2026-12-25 (public beta C7: the `Incidents` port, the autopilot's global kill in production; earlier 2026-12-03, Bangladesh contingency panel)
> Manifest: `services/core/internal/modules/ops/module.go` · Version: 1.0.0 · Tier: platform
> Binding: [contract §11](../00-architecture-contract.md), [ADR-0014](../../adr/0014-manifest-driven-ops-control-plane.md)
> (manifest-driven console), [ADR-0020](../../adr/0020-knowledge-base-as-code.md) (KB served read-only),
> D-059 / D-063 / D-064 ([decision log](../../decisions/decision-log.md)). SDK: `packages/sdk/src/modules/ops.ts`.

## 1. Purpose

`ops` is the backend of the Owletly operations console (`apps/ops`). It lets a platform administrator see and steer
every module and every tenant from one place, without module-specific code: the console renders each module from
its manifest (settings form from the JSON Schema, flags, actions, health, events, jobs, metrics), and `ops` applies
the change through the platform services, audits it with before/after and publishes an `ops.*` event in the same
transaction. It also owns global maintenance mode, incidents and the read-only knowledge base view.

Out of scope: tenant-facing UI or data (ops never reads another module's schema; it sees business activity only
through `platform.*` tables and the outbox), billing, and user management inside a tenant (that is `identity`; ops
only asks identity to create a new tenant's first owner).

## 2. Manifest summary

| Field | Value |
|---|---|
| ID / Product / Name | `ops` / `owletly` / `Owletly ops` |
| Colour | `#1C1917` |
| DependsOn | `identity` — the request authenticator ops decorates and the users API that creates a tenant's owner |
| Permissions | 25 keys, all `ops.*` (`ops.training_export.run` added 2026-12-25, beta D5: not a `*.read` key, so never a read-only operator's) (table in §5; `ops.billing.read` added 2026-12-02). Every platform admin holds all of them; admins listed in `read_only_operators` hold only the `*.read` keys. Tenant roles never grant ops permissions. |
| Settings | Platform-wide only (ops refuses a tenant layer). Spec keys: `maintenance_mode` (false), `maintenance_message`, `auto_incident_on_kill_switch` (true), `audit_retention_days` (2555, at least 7 years), plus 19 tuning keys (§8) |
| Flags | `ops.tenant_data_view_events` (true), `ops.incident_timeline_sync` (true), `ops.tenant_creation` (true) |
| Actions | `ops.vacuum_idempotency_keys`, `ops.prune_events_buffer` (dangerous), `ops.reindex_kb`, `ops.enforce_audit_retention` (dangerous), `ops.invalidate_caches`. All global scope. |
| Publishes | `ops.kill_switch.engaged`, `ops.kill_switch.released`, `ops.setting.updated`, `ops.flag.changed`, `ops.module.enabled`, `ops.module.disabled`, `ops.action.executed`, `ops.tenant.created`, `ops.tenant.status_changed`, `ops.incident.opened`, `ops.incident.updated`, `ops.incident.resolved`, `ops.tenant_data.viewed` ([event catalog §3.1](../event-catalog.md)) |
| Consumes | None. Ops reacts to nothing: every change originates in an operator request. |
| Integrations | None used directly. `GET integrations` reports every module's integration mode and masked credential presence. |
| Metrics | `ops_actions_total`, `ops_kill_switch_changes_total`, `ops_settings_writes_total`, `ops_flag_writes_total`, `ops_tenant_changes_total`, `ops_maintenance_rejections_total`, `ops_maintenance_mode`, `ops_kb_requests_total`, `ops_tenant_data_views_total`, `ops_incidents_total`, `ops_audit_rows_past_retention` |

## 3. Domain model

Ops has no business aggregate of its own. It applies rules on top of the platform's records:

**Kill switch** (`platform.kill_switches`, D-059 / D-064). Scope is global (`tenant_id` null) or one tenant. Rules:

| Invariant | Enforced by | Test |
|---|---|---|
| `identity`, `ops` and every module in `kill_switch_protected_modules` can never be killed or disabled | `validateKill`, `enablementProblem` → 422 `kill_switch_forbidden` / `module_protected` | `TestValidateKill`, `TestEnablementProblem` |
| A reason is required (≤ 500 chars) | `validateKill` → 422 field `reason` | `TestValidateKill` |
| With `require_incident_for_global_kill` on, a global kill needs an **open** incident (`incident_code`, or `INC-NNNN` in the reason) or `approved_by` naming a *different* operator — not the operator's own user id, display name or email (case-insensitive) | `validateKill`, `engageKill`, `selfApproval` → 422 `global_kill_needs_approval` | `TestKillSwitchLinksExistingIncidentAndTwoPersonRule`, `TestReviewSelfApprovalByEmailRefused` |
| In production (`OWLETLY_ENV=prod`) the rule above always holds for the **autopilot**'s global kill switch (`pilot`), whatever the setting says: it stops every workspace's owner-controlled autopilot at once (public beta C7, [ADR-0030](../../adr/0030-agent-runtime-and-owner-policies.md) §7); per-workspace switches are not affected | `incidentForGlobalKillInProd`, `killPolicyFor` | `TestPilotGlobalKillNeedsAnIncidentInProd` |
| Engaging a new switch with no incident and `auto_incident_on_kill_switch` on opens exactly one DRAFT incident linked to the switch (`ops.incident_meta`), also under concurrent engages (engage and release of one switch take a transaction advisory lock `kill:<module>:<scope>`) | `engageKill` | `TestKillSwitchEndToEnd`, `TestReviewConcurrentKillSwitchOpensOneDraft` |
| Kill-switch policy (protected modules, two-person rule) is read with `policySettings`: 503 `settings_unavailable` when the settings store fails, never the permissive defaults | `engageKill`, `setTenantModule`, `createTenant` | `TestReviewStaleOpsSettingFailsSafe` |
| Re-engaging updates the reason and appends to the linked incident; it never opens a second draft | `engageKill` | `TestKillSwitchLinksExistingIncidentAndTwoPersonRule` |
| Release deletes the row (D-064) and, with `ops.incident_timeline_sync` on, appends a note to every open incident linked to that switch | `releaseKill` | `TestKillSwitchEndToEnd` |

**Incident** (`platform.incidents`, codes `INC-NNNN`). Status flow:

```mermaid
stateDiagram-v2
  [*] --> investigating
  investigating --> identified
  identified --> monitoring
  investigating --> monitoring
  monitoring --> resolved
  identified --> resolved
  investigating --> resolved
  resolved --> investigating: reopen (PATCH status)
```

A draft (auto-opened by a kill switch) is confirmed with `PATCH {draft: false}` or dismissed with `DELETE`; only
drafts can be deleted (422 `incident_not_draft`). Resolving sets `resolved_at` and appends a timeline entry. Patch
rules are table-tested in `TestApplyIncidentPatch`; codes in `TestIncidentCodes`.

**Tenant status.** `active ⇄ suspended` (and `archived`). A suspended tenant gets `403 tenant_suspended` on every
`/v1` route (enforced by the platform tenancy guard). Module enablement checks dependencies: enabling a module whose
dependency is off gives 422 `dependency_disabled`; disabling a module that enabled modules depend on gives 422
`dependents_enabled` unless `force: true` (`TestEnablementProblem`). Enablement changes of one tenant are serialised
(advisory lock `modules:<tenant>`), so disabling a dependency while a dependent is being enabled can never leave the
dependent on alone (`TestReviewConcurrentEnablementKeepsDependencies`). Tenant codes are validated on create and
patch: country `^[A-Z]{2}$`, currency `^[A-Z]{3}$`, locale BCP 47, timezone an IANA name (`""` and `Local` are
refused: `time.LoadLocation` reads them as UTC / the server zone).

**Secret settings** (§10). A settings property is secret when its schema has `writeOnly: true`,
`format: "password"`, `x-secret: true` or `x-sensitive: true`. Reads return a placeholder (`••••••••` or
`••••••••1234`); writing the placeholder back keeps the stored value (`TestRestorePlaceholdersRoundTrip`,
`TestSecretMaskingRoundTrip`). A tail is shown only for tokens and keys: secrets whose name looks like a password,
passphrase, passcode, PIN, OTP or private key never reveal any character (`TestReviewPasswordsNeverRevealTail`).
An action run's audit row masks input and result keys that look like credentials (password, passphrase, secret, a key
ENDING in `token` such as `access_token` or `bot_token`, API or private key, credential, OTP, PIN) and schema-marked
secrets; counts of action tokens (`tokens`, `tokens_left`, `top_up_tokens`, …) are kept, so the audit of
`billing.grant_tokens` and `billing.adjust_tokens` records how many tokens moved (review 2026-12-11;
`TestRedactKeepsTokenCountsAndMasksCredentials`).

**Maintenance decision** (`maintenanceBlocks`, `TestMaintenanceBlocks`): blocked when maintenance is active
(`maintenance_mode` and not past `maintenance_until`) unless the module is `ops` or `identity` (always exempt:
operators sign in through identity to end maintenance; the schema also requires `identity` in
`maintenance_exempt_modules`, `TestReviewIdentityStaysReachableDuringMaintenance`) or in
`maintenance_exempt_modules`, the surface is `/hooks` and `maintenance_block_hooks` is off, the caller is a
platform admin on `/v1` and `maintenance_allow_platform_admins` is on, or the tenant is in
`maintenance_allowed_tenant_ids`.

## 4. Data

| Table | Purpose | Notes |
|---|---|---|
| `ops.incident_meta` | Annotates `platform.incidents`: draft flag, source (`manual` / `kill_switch` / `seed` / `module`: opened by a module through `contracts.Incidents`, migration 0005), `source_key` (a module's caller key under the module, unique where set: one incident per key, migration 0006), the kill switch (module + tenant) that opened or is linked to the incident | Not tenant-owned (incidents are platform records). Row-level security admits only platform transactions (policy `platform_only`: `app.bypass_rls = 'on'`), so module code in `db.InTenantTx` sees and changes nothing (`TestReviewIncidentMetaIsPlatformOnly`). PK `incident_id` → `platform.incidents` ON DELETE CASCADE. Low volume. |

Platform tables ops reads and writes (always in `db.InPlatformTx` / `InPlatformReadTx`, through the platform stores
where one exists): `tenants`, `tenant_modules`, `kill_switches`, `module_settings`, `feature_flags`, `incidents`,
`audit_log` (read; writes via `audit.Logger`), `jobs`, `outbox`, `inbox`, `idempotency_keys`.

Migrations: `0001_schema.sql` creates schema `ops`; `0002_incident_meta.sql` creates `ops.incident_meta` and its
two partial indexes; `0003_incident_meta_rls.sql` enables and forces RLS with the `platform_only` policy;
`0004_audit_retention_floor.sql` (settings data only, BUG-0132) raises a stored `audit_retention_days` below 2555 to
2555, keeping the old value in the audit log (`ops.settings.audit_retention_raised`; re-runnable:
`SELECT ops.raise_audit_retention_floor();`), since a layer holding a value the new schema refuses would fail every
later write of the ops layer, `PUT /ops/v1/maintenance` included. `0005_incident_source_module.sql` adds the source
`module` and `0006_incident_source_key.sql` the column `source_key` with its partial unique index (public beta C7).
Retention: `platform.audit_log` rows older than `audit_retention_days` are removed by the daily
`ops.audit_retention` job through `platform.prune_audit_log(cutoff)` (platform migration `0004_audit_prune.sql`,
BUG-0132, 2026-12-12). The function is the runtime's only way to delete audit rows: it runs as the table owner and
caps the cutoff at 7 years (security.md §6.3). The table's trigger lets a DELETE through only for the table owner, with
the setting `owletly.audit_prune` on (the function turns it on with `set_config` around its DELETE and off right after;
not a `SET` clause, which production's non-superuser migrator may not use for that parameter), and only for rows older than 7 years,
so the owner could also delete such rows by hand with the setting on, never younger ones; `owletly_app` has no DELETE
privilege. UPDATE and TRUNCATE stay refused for everyone. The job's dry run and the gauge `ops_audit_rows_past_retention` use the same effective cutoff;
the gauge is set once the transaction has ended, so a prune that rolled back still counts its rows.
A run that deletes rows writes the audit row `ops.audit_log.pruned` (resource `platform.audit_log`, `after`: `deleted`,
`cutoff`, `retention_days`; actor the operator, or `system:ops.audit_retention` for the daily job) in the same
transaction as the delete, so every deletion of audit rows leaves a trace.

## 5. API

All routes are mounted at `/ops/v1` behind `Authenticate → RequireAuth → RequirePlatformAdmin → Idempotency`.
API keys are refused (403 `platform_admin_required`). Every `POST` honours `Idempotency-Key`. Every mutation accepts a
`reason` (body, or `X-Ops-Reason` header) that lands in the audit row.

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /me` | `ops.overview.read` | Operator identity, read-only flag, effective permissions |
| `GET /overview` (`?fresh=true`) | `ops.overview.read` | Tenants by status, orders today across tenants (Asia/Dhaka day), events/min, outbox pending/failed/dead, jobs pending/failed/dead, module health matrix, integration modes, maintenance, kill switches, open incidents, system, **`billing`** (ADR-0021: `subscriptions` by status — active, trialing, past_due, grace, suspended, cancelled, none — and `mrr_minor` per currency for paid-up and dunning subscriptions, yearly / 12; `source` `port_stats` when the billing port offers platform statistics, else `per_tenant` through `contracts.Billing.Subscription`, at most 2,000 tenants, `complete`; absent without billing) |
| `GET /maintenance` · `PUT /maintenance` | `ops.overview.read` · `ops.maintenance.manage` | Read / switch maintenance (`enabled` **required** — 400 without it, so a message-only update can never switch maintenance off; `message`, `until`, `retry_after_seconds`) |
| `GET /modules` · `GET /modules/{id}` | `ops.module.read` | Manifests + health + enablement counts + kill switches |
| `GET /modules/{id}/settings?tenant_id=` | `ops.settings.read` | Global, tenant and effective layers, secrets masked |
| `PUT` / `PATCH` / `DELETE /modules/{id}/settings?tenant_id=` | `ops.settings.write` | Replace / merge / reset a layer; JSON-Schema validated (422 `settings_invalid` with field errors); `expected_version` → 409 `settings_version_conflict` (writers of one layer are serialised, so this also holds for the first write of a layer). Turning billing's `bd_card_contingency_counsel_cleared` on needs a `reason` (400 `validation_failed`, field `reason`; audited with it — name counsel's written advice) |
| `GET /modules/{id}/flags` | `ops.flag.read` | The module's flags with global and tenant overrides |
| `GET /modules/{id}/actions` · `POST /modules/{id}/actions/{key}` | `ops.module.read` · `ops.action.run` | List / run an action (`input`, `tenant_id`, `confirm`); dangerous ones need `confirm: true` (422 `confirmation_required`) |
| `GET` / `POST` / `DELETE /modules/{id}/kill-switch` | `ops.module.read` / `ops.kill_switch.manage` | List / engage (`reason`, `tenant_id?`, `incident_code?`, `approved_by?`) / release (`?tenant_id=`) |
| `GET /modules/{id}/events` (`?kind=published\|consumed`, `?type=` prefix, `?since=`, `?tenant_id=`) | `ops.event.read` | Events the module published (outbox `source`) or consumed (inbox), last 24 h by default; `tenant_id` filters both kinds |
| `GET /modules/{id}/jobs` (`?status=`, `?kind=`, `?tenant_id=`, `?limit=` ≤ 200, `?cursor=`) | `ops.job.read` | Jobs whose kind belongs to the module; an unknown `status` is 400 |
| `GET /modules/{id}/metrics` | `ops.module.read` | The module's declared metrics with current values |
| `GET /kill-switches` | `ops.module.read` | Every engaged switch |
| `GET /flags` · `PUT /flags` · `GET` / `PUT` / `DELETE /flags/{key}` | `ops.flag.read` / `ops.flag.write` | Flags CRUD, global or per tenant (`value: null` or `DELETE` clears the override). **Counsel gate** (2026-12-03): engaging `billing.bd_card_contingency` (`value: true`, global or per tenant) asks billing's `CardContingencyGate` first — in live mode without `billing.bd_card_contingency_counsel_cleared` it is refused with 422 `counsel_not_cleared` (detail = the counsel warning; logged; audited `ops.flag.refused`); an allowed engagement's audit row carries `counsel {live, counsel_cleared, counsel_warning in live mode}`. Switching off or clearing is never blocked |
| `GET /tenants` (`?q=`, `?status=`) · `POST /tenants` | `ops.tenant.read` · `ops.tenant.manage` | List (keyset) / create tenant + optional owner (`ops.tenant_creation` flag) |
| `GET /tenants/{tid}` · `PATCH` (or `PUT`) `/tenants/{tid}` | `ops.tenant.read` · `ops.tenant.manage` | Detail with modules and usage / change `name`, `status` (`active` \| `suspended` \| `archived`), `plan`, `timezone`, `locale`, `metadata` |
| `GET /tenants/{tid}/modules` · `PUT /tenants/{tid}/modules/{module}` | `ops.tenant.read` · `ops.tenant.manage` | Enablement with dependency checks (`enabled`, `force?`) |
| `GET /billing/revenue` (`?from&to` YYYY-MM-DD or RFC 3339, `to` exclusive, default the current month as dates; dates are calendar days in each rail's filing time zone, the zone its month rows are counted in, passed to billing as `from_date` / `to_date`, while an RFC 3339 time on either side is the same instant on every rail, BUG-0548, ADR-0028; `&reporting_currency&holder=lumetrix&account=bkash\|nagad\|stripe&currency` — `holder` is `lumetrix` or absent, any other value 400 `validation_failed` (D-1675, 2026-12-22); a legacy `holder=bkash\|nagad\|stripe` is read as the account; `&format=csv`) | `ops.billing.read` | Owletly's own subscription revenue through `contracts.Billing.Revenue` on **two reconciling levels** (founders, 2026-12-02): per **settlement account** (bKash, Nagad, Stripe, every one Lumetrix's since ADR-0028; `by_account`) and per **holder entity** (Lumetrix: one row per currency, BDT = bKash + Nagad, AUD / USD = Stripe; `by_holder`), × currency (× plan × month in `rows`) — invoiced, collected, VAT withheld at source, tax collected, refunded, outstanding, net revenue excluding tax —, tax per rail regime, MRR / ARR per holder × currency, the total in a reporting currency (a management view) with the FX rates used and converted per account and per holder (exact sums), and `reconciliation {balanced, checked, mismatches}`; a currency without a rate is left out and named. CSV: one table with `holder`, `account`, `account_label` columns, `row_type` detail \| account_total \| holder_total \| currency_total \| fx_rate \| reporting_account \| reporting_holder \| reporting_total \| reconciliation, decimals in each currency's exponent, free text guarded against spreadsheet formulas. 400 bad dates / format / filters; 503 `billing_unavailable` without billing |
| `GET /billing/tax-summary` (`?from&to&holder&country&format=csv`; the period as for the revenue report) | `ops.billing.read` | VAT / GST on Owletly's invoices for filing support (`contracts.Billing.TaxSummary`): per holder entity (`lumetrix`; `?holder` as for the revenue report; never split by account) × regime country × regime × code × currency × month — taxable value, output tax, tax paid, VAT withheld, certificates pending, credit notes, voids (`voids`, `voided_taxable_minor`, `voided_tax_minor`), net tax (output tax − credit-note tax − voided tax), `verified_by_adviser`; legacy invoices counted apart. Voids follow the revenue report's rule (P2-08 / D-1442, BUG-0990, 2026-12-18): an invoice voided in a later month, or after the period ends, stays in its issue month's invoice basis and is reversed in the month of the void (a decreasing adjustment, so a filed month never changes); one voided in its own month counts in neither. CSV columns `voids`, `voided_taxable`, `voided_tax` sit before `net_tax` (inserted 2026-12-18; every later column moved 3 places right; kb/runbooks/tax.md lists them). Not a return |
| `GET /payments/contingency` (`?tenant_id=&reason=`) | `ops.flag.read` | The **Bangladesh contingency panel** (founders 2026-12-03, D-585 / D-586): every switch the card contingency involves, in display order — Flow B (shopper side, `payments`): `payments.provider.{bkash,nagad}.enabled`, `payments.bd_card_contingency`, `payments.provider.sslcommerz.enabled`, `payments.provider.stripe.enabled`, `payments.live_mode`; Flow A (subscription side, `billing`): `billing.provider.{bkash,nagad}.enabled`, `billing.bd_card_contingency`, `billing.live_mode`, `billing.suspend_on_nonpayment` — each with `side`, `provider`, `kind` (kill \| contingency \| live_mode \| dunning), `purpose`, `registered`, `default`, `global` / `global_effective`, the per-workspace `overrides` and, with `tenant_id`, `tenant` / `tenant_effective`; `engaged` (shopper / subscription contingency globally, kill flags off globally, pilot counts); `counsel` (billing's gate: `live`, `counsel_cleared`, `blocked`, the setting `billing.bd_card_contingency_counsel_cleared`, the `warning` to show); `billing` (billing's side through `CardContingencyDetail`: currency, issuer, holder, account, invoice prefix, mode, readiness of the team's bKash / Nagad / Stripe platform accounts, workspaces on the card rail by status); with `tenant_id`: `tenant` (country, `bangladesh`, the subscription and `on_card_rail`, the Flow B `payment_providers` with the readiness of the merchant's own credentials) — an audited tenant-data read (`payments.contingency`); `runbook`. It changes nothing: switching uses `PUT /flags/{key}` (audited). 400 bad `tenant_id`, 404 unknown tenant |
| `GET /tenants/{tid}/pos/day?date=YYYY-MM-DD&branch_id=` | `ops.tenant.read` | **The workspace's POS day (2026-12-25, public beta B5, `pos_reads.go`)** over `contracts.POSDays` ([pos.md §3.1](pos.md)): the sessions opened on the date (default today in the workspace's time zone), per branch and in total — sales, refunds, till cash, recorded wallet and card receipts, the difference and `reconciled`, by method what the merchant's statement confirmed in books and what awaits one, expected and counted cash, the variance. An **audited tenant-data read that requires the access reason** (400 `validation_failed` field `reason` without one, checked before pos is asked; resource `pos.day`, id the date); pos' own 400 for a bad date passes through; 404 unknown tenant; 503 `pos_unavailable` without pos. Record-only (D-587, D-1679): it moves no money. The apps/ops tenant page's **POS day** card reads it on the operator's request only |
| `GET /shield/calibration`, `GET /tenants/{tid}/shield/calibration?reason=` | `ops.module.read`, `ops.tenant.read` | **shield's calibration (2026-12-25, public beta D6, `shield_reads.go`)** over `contracts.RiskCalibration` ([shield.md §10.3](shield.md)): the network's view (every workspace's latest daily snapshot added up, per decision band and model version, and the workspaces counted by verdict — none, gathering, skilled, unskilled — with no workspace named: aggregates only, and only from three workspaces with labelled orders — below, `suppressed` with only the number of workspaces, so that neither the view alone nor one audited read beside it gives one workspace's figures; since the 2026-12-26 D6 review, which dropped the per-workspace rows because one workspace's figures are business data read only through the audited view) and one workspace's snapshot with 30 days of history — a read of that workspace's data, so the access reason is required (400 without it) and audited (`ops.tenant_data.viewed`, resource `shield.calibration`, the snapshot's day); 503 `shield_unavailable` without shield. apps/ops: the shield module page's **Calibration** card |
| `GET /tenants/{tid}/billing` | `ops.tenant.read` | The workspace's subscription (`contracts.Billing.Subscription`: plan, status, rail, collection, amount, period, legal issuer …; `checkout_pending` since 2026-12-19: a card checkout is remembered and not adopted yet, so the Billing panel offers **Sync from Stripe** on the wallet rail too, BUG-0991), entitlements and `in_good_standing`; since 2026-12-12 (BUG-0453) its latest 25 **`invoices`** from billing, newest first (`contracts.BillingInvoices`: id, number, kind, plan, rail, status, currency, amount, amount due, settlement account, period, due, paid / voided with reason, payment reference) and `invoices_more` — `invoices` is null when billing cannot list them (the ops app then folds billing's invoice events, about 7 days); audited tenant-data read; 503 `billing_unavailable` without billing; 404 unknown tenant (ADR-0021 Flow A) |
| `GET /jobs` · `GET /jobs/stats` · `GET /jobs/{jid}` | `ops.job.read` | Jobs by status / kind / tenant (`?limit=` ≤ 200 with a correct `next_cursor` at the cap); a tenant-filtered list or a tenant job's detail (its payload is tenant data) is an audited tenant-data read. The stats count rows by status and by kind and give `oldest_due_seconds` (the oldest due row of any kind; a kind no worker runs counts, as in the vmalert rule) and `oldest_due_registered_seconds` (only the kinds in `registered_kinds`, the rows a worker will claim; 2026-12-18, BUG-1041) |
| `POST /jobs/{jid}/retry` · `POST /jobs/{jid}/cancel` | `ops.job.manage` | Retry a failed or dead job / cancel a job (`reason` required) |
| `GET /outbox` · `GET /outbox/dead-letters` | `ops.event.read` | Lag, failures, dead letters by consumer |
| `POST /outbox/replay` | `ops.event.replay` | Re-queue dead letters (`ids`, `event_id`, `consumer`, `all`) or make failing outbox rows due now (`retry_failing`, `type`) |
| `GET /events/recent` (`?source=`, `?type=` prefix, `?tenant_id=`, `?since=`, `?pending=`) | `ops.event.read` | Recent events from the outbox, last 24 h by default |
| `GET /audit` (`?tenant_id=`, `?actor=`, `?action=` prefix, `?module=`, `?resource=`, `?resource_id=`, `?from=`, `?to=`) | `ops.audit.read` | Audit log, newest first |
| `GET` / `POST /incidents` · `GET` / `PATCH` / `DELETE /incidents/{iid}` | `ops.incident.read` / `ops.incident.manage` | Incidents CRUD (`{iid}` is the id or `INC-NNNN`); `DELETE` dismisses a draft only |
| `POST /incidents/{iid}/timeline` · `POST /incidents/{iid}/resolve` | `ops.incident.manage` | Append an entry (`note`, `status?`) / resolve (`root_cause?`, `note?`) |
| `GET /feedback` (`?status=` comma list, `?severity=`, `?tenant_id=`, `?limit=` 1–200, `?cursor=`) · `GET /feedback/{fid}` · `GET /feedback/{fid}/screenshot` · `PATCH /feedback/{fid}` | `ops.incident.read` / `ops.incident.manage` | The testers' feedback desk (A-19) over notify's `contracts.FeedbackDesk` (503 `notify_unavailable` without it): list, one report, its screenshot (sandboxed, `nosniff`) / triage (`status?`, `assignee?`, `bug_ref?`, `note?`, `notify_submitter?`). Reads are audited `ops.tenant_data.viewed` with the access reason (`?reason=` / `X-Ops-Reason`): the list once per workspace in the page, a report or screenshot per item (§13, 2026-12-07 and 2026-12-11) |
| `GET /kb` (`?q=` search) · `GET /kb/*path` | `ops.kb.read` | KB tree and search / one Markdown file (JSON) or image (raw) |
| `GET /system` · `GET /metrics/summary` | `ops.system.read` | Versions, uptime, db/nats/redis/brain status / counters; `ai` (beta D4, `AIDeployment`): owletly-brain's deployment report (`GET /v1/info` → `deployment`, 3 s budget) — `ai_profile`, `selfhosted`, `model_review` (the committed review for the profile: run, status, valid, accepted and rejected replies; never the rater) and `model_review_accepted` (true only for a valid accepted review of the profile the server runs: never without a profile, never another profile's), or `error` when brain cannot say; on the System view rather than module Health so no health poll calls the brain; System page → "AI model" card ([ai.md](../ai.md) §6.4) |
| `GET /integrations` | `ops.integration.read` | Per tenant and module: provider mode (simulator / live) and which credentials are present, masked. With `?tenant_id=`: **`payment_providers`** — every payment provider of the tenant (`contracts.Payments.ListProviders`: `available` in the country pack, `enabled`, `ready`, `default`, `mode`, `methods`, `reason`) with `credentials_configured` and the masked `credentials` the **payments** module stores for it (never a value; each path once — billing's platform credentials for Flow A are listed under billing's own integrations, never as the merchant's); and, when payments offers `contracts.PaymentProviderOverrides` (2026-12-18, BUG-0481), **`payment_provider_override`** — the operator's override of the tenant's payment providers: `allowed` (the providers its country pack offers now, the only ones an override may keep), `active`, `providers` (kept), `withheld` (listed above with reason `operator_override`), `reason`, `set_by`, `set_at`; omitted when it cannot be read. It is set and cleared with the payments actions `payments.set_provider_override` / `payments.clear_provider_override` (a reason each; payments.md §15). The global view's tenant rows carry `payments` (provider → `ready (<mode>)` or the reason) |
| `GET /connect/connections?platform=&status=&limit=` | `ops.integration.read` | **Connections of every workspace, disconnected ones included (2026-12-05)**, newest first: tenant and connection ids, platform, status, mode, connected / disconnected at, last error code, `ops_killed`, `failed_imports`. No names or other workspace data, so not audited as a tenant read; `contracts.ConnectOps.OpsAllConnections` ([connect.md](connect.md) §7.1) |
| `GET /tenants/{tid}/connect/connections/{cid}/order-links?status=failed\|imported\|skipped\|all&limit=&cursor=` | `ops.tenant.read` | **A connection's order links (2026-12-05)**, failed imports by default (import error, attempts, dismissal, fulfillment and ready-to-ship state; never buyer data), keyset-paged; an audited tenant-data read (resource `connect.order_links`). Dismiss one on the owner's request with the action `connect.dismiss_import` |
| `GET /connect/platforms` · `GET /connect/app-credentials` · `GET /connect/meta/data-deletions?status=&code=&before=&limit=` · `GET /connect/privacy-reviews?ref=` | `ops.integration.read` | **Owletly connect read views (2026-12-05, `connect_reads.go`)**, global: connect's platform profiles (pinned API version, live gate, docs, capabilities, rate-limit notes, live adapter registered, app configured, flag state, live connection counts); Owletly's app per platform (whether the server environment configures it, client id, masked secret / extra hints each with its `OWLETLY_<PLATFORM>_*` variable name (`source: platform_env`, D-1676; `none` when the environment has no app — nothing is sealed since CRED-2, 2026-12-22), the environment section's variable names set or not, the operator's public extras and `api_version` — never a secret); closer's Meta data deletion requests with the catalog connections each flagged; connections waiting for a privacy review. Relayed from `contracts.ConnectOps` / `contracts.MetaPrivacy` ([connect.md](connect.md) §7.1); 503 `connect_unavailable` / `closer_unavailable` |
| `GET /credentials` (alias `GET /platform-credentials`) | `ops.integration.read` | **Platform credential presence (2026-12-22, D-1676 / CRED-2, `platform_credentials.go`)**: every provider of `config.CredentialProviders()` with `configured` and its variables `{env, key, set, optional, public, hint ••••last4, value}` — `value` for public identifiers only (app ids, client ids, publishable key, sender ids), a hint for a set secret, never a value; `configured` names, `template` (`deploy/prod/.env.example §5.7`). Read from the integrations hub (`Hub.Platform()`), never from the database. System page → Platform credentials |
| `POST /training/exports` · `GET /training/exports?limit=` | `ops.training_export.run` · `ops.audit.read` | **The de-identified training-data export (2026-12-25, beta D5; `training_export.go`)**: body `{reason, since?, until?}` (reason required; default the last 30 days, at most 366, never in the future). For every active workspace opted in when it runs (closer's `contracts.TrainingPolicy`: flag `closer.training_opt_in` and the owner's consent row in `closer.training_consents`), each module's `contracts.TrainingSource` (closer's sandbox messages, sales' orders, connect's listing drafts); every record checked again for provenance `owletly` and consent `granted` and in the period, else dropped and counted `rejected` (logged as a defect, D-746). Ids become HMAC pseudonyms under `OWLETLY_TRAINING_EXPORT_PEPPER` (`platform/deid`), times their day. 201 `{manifest, data_jsonl}` once: the manifest (format and version, versions of the de-identification rules, core and the modules, the pepper's fingerprint, workspaces, counts per kind, rejected, bytes, SHA-256 of the data) is kept in `ops.training_exports` with the workspaces' ids, the data never (not even for an `Idempotency-Key` replay: `NoReplay`); audited `ops.training.exported`. 429 `rate_limited` after three **attempts** in 24 hours (platform-wide): the ledger row is written (outcome `running`) under a lock before any record is read and ends `exported`, `too_large` or `failed` (audited `ops.training.export_failed`), so a refused or failed export counts too and the full scan cannot be repeated without bound. 422 `export_too_large` above 50 000 records, 503 `training_export_unconfigured` without the pepper. `GET` lists the attempts' manifests with their `outcome` (only an exported one has a SHA-256 and workspaces). Runbook: [ai-models.md](../../runbooks/ai-models.md) §8.6 |
| `GET /tenants/{tid}/connect/connections[?include_disconnected=false]` · `…/connect/connections/{cid}` · `…/{cid}/runs?status=&kind=&limit=&cursor=` · `…/{cid}/webhooks?status=&topic=&limit=&cursor=` · `…/{cid}/dead-letters` · `GET /tenants/{tid}/connect/meta` · `GET /tenants/{tid}/api-keys` | `ops.tenant.read` | **One workspace's connect, Meta and API-key data (2026-12-05)**, each an **audited tenant-data read that requires the access reason** (P2o, NEW-17 interim, CF-14: `?reason=` or `X-Ops-Reason`, at least 3 characters, else 400 `validation_failed` field `reason`; `ops.tenant_data.viewed` with the reason, resources `connect.connections`, `connect.connection`, `connect.sync_runs`, `connect.webhook_inbox`, `connect.dead_letters`, `closer.meta_connect`, `identity.api_keys`): connections (disconnected ones included by default), one connection with counts, sync runs with their error text, the webhook inbox with replay eligibility, dead letters (dead webhooks + the connection's dead `connect.*` jobs), the Meta logins (no name, a masked id) / assets / CAPI / catalog connections, and the API keys (prefix, scopes, roles, created, last used, `expires_at` null, revoked; `contracts.APIKeyDirectory`). 404 unknown tenant (never relayed); 503 when the providing module is missing |

Public routes and hooks: none.

Error codes introduced: `platform_admin_required`, `maintenance` (503, with `retry_after` / `maintenance_until`
meta), `settings_invalid`, `settings_version_conflict`, `global_only`, `confirmation_required`,
`action_not_runnable`, `kill_switch_forbidden`, `module_protected`, `global_kill_needs_approval`,
`dependency_disabled`, `dependents_enabled`, `incident_not_draft`, `kb_path_invalid`, `kb_file_too_large`,
`kb_unavailable`, `identity_unavailable`, `owner_provisioning_failed`, `feature_disabled`, `invalid_cursor`,
`settings_unavailable` (503), `probe_failed`, `counsel_not_cleared` (422, 2026-12-03). Platform codes ops relies on: `module_killed` (503), `module_disabled` (403),
`tenant_suspended` (403).

## 6. Ports and integrations

| Port / integration | Direction | Notes |
|---|---|---|
| `contracts.Incidents` | provides | `OpenIncident`: a business module opens an incident for the operators — validated as an operator's, written with source `module` and author `system:<module>`, audited `ops.incident.opened`, the `ops.incident.opened` event published, in one platform transaction (public beta C7: the autopilot's anomaly stop, [pilot.md](pilot.md) §10). With a `Key` (at most 200 characters) it is idempotent: the same module and key return the incident already opened, with no second audit row or event (a transaction advisory lock on the key; `TestIncidentsPortOpensOncePerKey`) |
| `httpx.ModuleChecker` | provides | `Guard`: maintenance check, then the tenancy checks (killed / disabled / suspended). Effective on every surface once Platform passes it as `RouterConfig.Guard` (§12). |
| `httpx.Authenticator` | decorates | `maintenanceAuthenticator` wraps identity's authenticator so that authenticated `/v1` requests honour maintenance today |
| identity users API (`POST /v1/identity/users`) | consumes (in-process) | Creates a new tenant's owner through identity's own router, as a synthetic owner principal carrying the operator's identity, so identity audits it. No identity package is imported. |
| `d.Platform` (Registry, Tenancy, Incidents, Relay, System, Tokens) | consumes | Platform tier only |
| `contracts.Billing` | consumes (billing, lazy, optional) | `Subscription`, `Entitlements` (tenant billing, overview counts and MRR); `Revenue`, `TaxSummary` (`/billing/revenue`, `/billing/tax-summary`); the optional `Stats(ctx) (counts, mrr, error)` — billing's port provides it since 0.2, so the overview's billing block is `port_stats`; the optional `RecentInvoices` (`contracts.BillingInvoices`, 2026-12-12) for the tenant billing view's invoices |
| `contracts.POSDays` | consumes (pos, lazy, optional; 2026-12-25, B5) | `POSDay` for `GET /tenants/{tid}/pos/day` |
| `contracts.RiskCalibration` | consumes (shield, lazy, optional; 2026-12-25, D6) | `NetworkCalibration` and `Calibration` for `GET /shield/calibration` and `GET /tenants/{tid}/shield/calibration` |
| `contracts.Payments` | consumes (payments, lazy, optional) | `ListProviders` for the integrations view and the contingency panel's workspace side; the optional `ProviderOverride` (`contracts.PaymentProviderOverrides`, 2026-12-18, BUG-0481) for the integrations view's `payment_provider_override` |
| billing's contingency extensions | consumes (optional interfaces on `contracts.Billing`, 2026-12-03) | `CardContingencyGate(ctx) (live, counselCleared bool, warning string, err error)` — the flag guard and the panel's `counsel`; `CardContingencyDetail(ctx) (map[string]any, error)` — the panel's `billing` block. Without them (or without billing) the panel shows `counsel.available: false` and the guard does nothing |

## 7. Events

| Event | Meaning |
|---|---|
| `ops.kill_switch.engaged` / `.released` | A switch was engaged or re-engaged / released |
| `ops.setting.updated` | A settings layer changed: `changed_keys` only, never values (D-063); `reset: true` when a layer was deleted |
| `ops.flag.changed` | A flag override was set (`enabled` = value now in force) or cleared (`cleared: true`) |
| `ops.module.enabled` / `.disabled` | Tenant enablement changed (also published for modules created disabled with a new tenant) |
| `ops.action.executed` | An action ran (`outcome` ok / failed); also audited |
| `ops.tenant.created` | A tenant was provisioned (published after the owner exists) |
| `ops.tenant.status_changed` | Suspended, reactivated or archived |
| `ops.incident.opened` / `.updated` / `.resolved` | Incident lifecycle (`draft: true` on auto-opened ones, `dismissed: true` when a draft is deleted) |
| `ops.tenant_data.viewed` | An operator read one tenant's data (tenant detail, tenant settings layer, tenant-filtered events, jobs or audit, a tenant job's detail, tenant integrations); de-duplicated per operator, tenant and resource within `tenant_read_audit_window_seconds` (the dedupe mark is dropped again when the audit write fails, so a retry is never served unaudited); flag `ops.tenant_data_view_events` |

Payloads: [event catalog §3.1](../event-catalog.md). Envelope `tenant_id` is the affected tenant, or nil for
platform-wide changes. Ops consumes nothing, so it has no inbox idempotency keys.

## 8. Settings, flags and actions

| Key | Kind | Default | Effect | Safe range / danger |
|---|---|---|---|---|
| `maintenance_mode` | setting | false | Every `/v1` and `/public` route answers 503 `maintenance`, except `/ops/v1`, `/healthz`, `/readyz`, `/metrics` and exempt modules | Prefer `PUT /maintenance`, which audits and sets message and window together |
| `maintenance_message` | setting | "Owletly is undergoing scheduled maintenance…" | `detail` of the 503 | 1–500 chars |
| `maintenance_until` | setting | "" | RFC 3339 end; maintenance ends on its own after it | A malformed value keeps maintenance on |
| `maintenance_retry_after_seconds` | setting | 300 | `retry_after` meta on the 503 | 0–86400 |
| `maintenance_exempt_modules` | setting | `["identity"]` | Modules that keep serving | Must contain `identity` (schema `contains`; 422 otherwise); `ops` and `identity` are exempt even if a stale layer omits them |
| `maintenance_allow_platform_admins` | setting | true | Platform admins' own `/v1` calls pass (smoke tests) | — |
| `maintenance_block_hooks` | setting | false | Also 503 on `/hooks` | Off keeps webhooks verified and stored (D-059) |
| `maintenance_allowed_tenant_ids` | setting | [] | Tenants exempt (internal verification tenant) | ≤ 50 |
| `auto_incident_on_kill_switch` | setting | true | Draft incident on engage | — |
| `auto_incident_severity` | setting | sev3 | Severity of drafts | sev1–sev4 |
| `require_incident_for_global_kill` | setting | false | Two-person rule for global kills (security.md §3.5) | Turn on in production |
| `kill_switch_protected_modules` | setting | [] | Extra never-kill modules | identity and ops are always protected |
| `audit_retention_days` | setting | 2555 | Audit rows kept (rows younger than 7 years are never deleted, BUG-0132) | 2555–3650; a stored value below 2555 (allowed before 2026-12-12) is read as 2555 and raised by migration `0004_audit_retention_floor` |
| `audit_tenant_data_reads` | setting | true | Audit operator reads of tenant data | — |
| `tenant_read_audit_window_seconds` | setting | 300 | De-dup window for read audits | 0 = audit every read |
| `secret_mask_visible_chars` | setting | 4 | Tail shown on token/key secrets of 12+ chars (never on passwords, PINs, private keys) | 0–4 |
| `read_only_operators` | setting | [] | Emails or user ids limited to `ops.*.read` | — |
| `overview_cache_seconds` | setting | 10 | Overview cache | 0–300 |
| `health_timeout_ms` | setting | 2000 | Per-module `Health()` timeout | 100–30000 |
| `events_rate_window_minutes` | setting | 5 | Window for events/min | 1–60 |
| `kb_index_ttl_seconds` / `kb_max_file_bytes` / `kb_max_files` | setting | 60 / 2 MiB / 5000 | KB cache and limits | — |
| `owner_provisioning_timeout_ms` | setting | 10000 | Timeout of the identity owner call | 1000–60000 |
| `ops.tenant_data_view_events` | flag | true | Publish `ops.tenant_data.viewed` (the audit row is written whenever `audit_tenant_data_reads` is on) | — |
| `ops.incident_timeline_sync` | flag | true | Kill-switch engage/release notes go to the linked incident timeline | — |
| `ops.tenant_creation` | flag | true | Allow `POST /tenants` (403 `feature_disabled` when off) | — |
| `ops.vacuum_idempotency_keys` | action | — | Deletes expired keys and in-progress keys older than `stale_in_progress_minutes` (15); `dry_run` counts only | Safe |
| `ops.prune_events_buffer` | action | — | Deletes published outbox rows and processed inbox rows older than `older_than_hours` (168); dead letters kept | **Dangerous**: removes replay history; the overview's "orders today" is counted from the outbox, so never prune below 24 h |
| `ops.reindex_kb` | action | — | Rebuilds the KB index now (this replica) | Safe |
| `ops.enforce_audit_retention` | action | — | Runs audit retention now; `dry_run` counts only | **Dangerous**: deletes audit history |
| `ops.invalidate_caches` | action | — | Drops this replica's settings, flags, tenancy, overview and KB caches | Safe |

## 9. Operations (runbook)

| Question | Answer |
|---|---|
| How do I know it is healthy? | `GET /ops/v1/modules/ops` → health `details`: `maintenance_mode`, `maintenance_active`, `guard_wired` (true once the platform routes through Guard), `kill_switches`, `open_incidents`, `draft_incidents`, `kb_available`. `degraded` = KB directory missing (`OWLETLY_KB_DIR`); `down` = platform tables unreadable. Metrics: `ops_maintenance_mode`, `ops_maintenance_rejections_total{module}`. |
| What are the usual failure modes? | 503 `maintenance` everywhere → maintenance left on or `maintenance_until` malformed → `PUT /ops/v1/maintenance {"enabled": false}`. · Identity can no longer be put into maintenance (always exempt; the schema refuses an exempt list without it), so operators can always sign in to end it. · A stored ops setting that does not decode (older build, hand edit) keeps its default and logs `ops: a stored ops setting does not decode` with the field; every other setting keeps working — repair the layer with `PATCH /ops/v1/modules/ops/settings`. · `POST /tenants` 422 `owner_provisioning_failed` → identity rejected the owner (field errors are prefixed `owner.`); the tenant was rolled back, so retry with the same slug. · KB 503 `kb_unavailable` → `OWLETLY_KB_DIR` unset or missing. |
| What does the kill switch do here? | Ops cannot be killed (D-064). For other modules ops engages the switch: their `/v1` routes answer 503 `module_killed`, their hooks keep verifying and storing (D-059). See [kill-switch runbook](../../runbooks/kill-switch.md). |
| How do I replay or repair? | `POST /ops/v1/outbox/replay` (`all`, `consumer`, `ids`, or `retry_failing`); consumers dedupe through `platform.inbox`. `POST /jobs/{id}/retry` for dead jobs. |
| Which jobs run? | `ops.audit_retention` every 24 h, 3 attempts, 10-minute timeout; `ops.finish_tenant_creation` once per created tenant, 15 minutes after it (5 attempts, 1-minute timeout, §12, BUG-0133) ([jobs runbook](../../runbooks/jobs.md)). |
| What can wake someone up? | `ops_maintenance_mode == 1` for longer than the planned window; a jump in `ops_kill_switch_changes_total`; open sev1/sev2 incidents in the overview ([incident matrix](../../logbook/incidents/README.md)). |

### 9.1 Console desks for the alpha Phase 2 (`apps/ops`, 2026-12-08)

The decisions the founders left with a person (alpha-plan §5) each have a place in the console. None adds an ops
endpoint: the pages run the owning module's manifest actions (`POST /ops/v1/modules/{m}/actions/{key}`, audited with
the operator, input and reason; dangerous ones need the confirmation the dialog collects) or read the audit log. A
read-type action (a queue or a list) runs when its view opens or on Refresh, never on a timer or on window focus,
because every run is an audited action (`apps/ops/src/lib/actions.ts`).

| Page (route) | What an operator does | Backend |
|---|---|---|
| **Pricing** (`/pricing`) | tab **Plans and tokens** (default, 2026-12-11, ADR-0027): edits each product's tier prices per currency (Free start and Pay as you go carry no fee), a plan's tokens a month, the token packs, the bundles of plans and each metered action's tokens; records the founders' approval; a card shows what owletly.com/pricing publishes (the date and status of the snapshot it was built from) and what it still shows differently. Tab **Module prices (v1)**: the module and bundle prices per currency, the terms (yearly months, plan ladder, pilot), the catalogue's history; retired when the founders approve v2 | billing settings `pricing` (v2) and `catalog` (v1), one audited `PATCH /ops/v1/modules/billing/settings` per save with `expected_version` (P2a, P2b) |
| **Tenant** → Action tokens (`/tenants/{tid}`, 2026-12-11) | the workspace's balance (available, allowance, held, owed), meter mode, tiers, open buckets and the last 30 days of its ledger; grants tokens (kind goodwill, compensation, alpha, pilot or correction; a reason; an optional expiry; above 50,000 a second operator approves), adjusts a zero-value bucket (signed, never below zero, confirmed; a paid pack is refunded instead), approves or rejects a grant waiting for this workspace | `billing.token_statement` (an audited read, on opening or Refresh), `billing.grant_tokens`, `billing.adjust_tokens` (dangerous), `billing.approve_token_grant`, `billing.list_token_grants` |
| **Billing desk** (`/billing`) | VAT withholding: approves or rejects a declaration (BIN checked on the NBR register; the workspace's slug typed), sees late and upcoming Mushak-6.6 certificates and whether a chaser is named. Refunds: resolves the ones a provider could not make (retry, refunded by hand with the reference, or a credit with the merchant's written request). Token grants (`?tab=tokens`, 2026-12-11): grants above the threshold waiting for a second operator across workspaces, approved or rejected with a note (the operator who asked is refused) | `billing.withholding_queue`, `billing.review_withholding` (P2u); `billing.list_refunds`, `billing.resolve_refund` (P2c); `billing.list_token_grants`, `billing.approve_token_grant` |
| **Revenue** → Prepaid action tokens (`/revenue`, 2026-12-11) | the token part of Owletly's own revenue report: per holder, settlement account and currency, packs sold (deferred revenue), usage revenue, breakage, refunds reversed and the liability at the period end; the liability per currency (never converted or added across currencies); promotional tokens (Free start, ops grants, plan tokens: no value) | `GET /ops/v1/billing/revenue` `tokens` (billing.md §3.14, ADR-0027 §9) |
| **Revenue** → Month-end rates and closing (`/revenue#month-end`) | fetches the published rates, approves or rejects a month's proposals once it has ended (in every holder's zone and in UTC: 00:00 UTC on the 1st, as the server decides, BUG-0548), closes an approved month (its month typed), lists closed months with their frozen AUD total | `billing.fetch_fx_rates`, `list_fx_proposals`, `review_fx_rates`, `close_month`, `list_revenue_months` (P2d) |
| **Tax** → Scheduled rate changes (`/tax#tax-schedule`) | sees each statutory change (scheduled, notice due, owners told, applied with the workspaces, codes and products moved) and runs the switch now | `books.tax_rate_changes {run}` (P2t); a change is scheduled with an operator override that has an effective date and a source |
| **Connect** → Queues (`/connect?tab=queues`) | Meta deletion reviews with their deadline (overdue first, P2i); "assist me" requests (take, done, cancel with a note the merchant reads, P2k); dismissals a payout may cover (NEW-33); account moves (NEW-35); settlement bookings and reconciliation decisions across workspaces (P2h) | `connect.list_assist_requests`, `connect.handle_assist_request`, `connect.list_dismiss_requests`, `connect.dismiss_import`, `connect.list_reconciliation_items {status?}`, `connect.resolve_privacy_review`; audit `connect.order.dismiss_requested` / `import_dismissed`, `connect.connection.account_move*`, `connect.settlement.*`, `connect.reconciliation.*` |
| **Connect** → Open platform → AI-assistant sign-in | lists the applications registered for `/mcp` sign-in (hosts they send people back to, never full addresses; workspaces connected; last use) and blocks or unblocks one (name typed, reason required) | `identity.oauth_clients`, `identity.oauth_block_client` (P2q) |
| **Feedback** (`/feedback`) | the testers' reports from every workspace, open ones first; triage sends only what changed (status, owner, `BUG-NNNN`, note, tell the submitter); a workspace's screenshot opens only with an access reason, sent as `?reason=` (D-923: fetch refuses a header value with ’ or Bangla). The list itself carries the full reports, so loading a page records one audited view (`ops.tenant_data.viewed`, resource `notify.feedback`) per workspace in it (2026-12-11) | `GET/PATCH /ops/v1/feedback…` (§5, A-19) |

Open dismissal requests and open reconciliation items are read across workspaces by connect's global actions (2026-12-08,
migration `0052_ops_money_queues.sql`): `connect.list_dismiss_requests` (each order link whose owner asked for a dismissal
not yet decided: ids, platform, the channel's order id and number, whether the platform collected the money, who asked,
when and why) and `connect.list_reconciliation_items {status?}` (open by default: ids, platform, reason, amounts in minor
units with the currency, times; never the report's text). The Queues page still rebuilds the dismissal queue from the
audit log (the newest `connect.order.dismiss_requested` per order link with no `connect.order.import_dismissed` after it,
`apps/ops/src/lib/connectQueues.ts`); moving it to `connect.list_dismiss_requests` is an apps task.

**Pricing.** Engineering's prices are a proposal until an operator records the founders' approval (P2-14). The page
applies one rule: a price edit on an approved catalogue makes it a proposal again (`approved_by` and `approved_on`
cleared) unless the same save records the founders' approval of the new prices, so prices the founders never saw can
never read as approved, and the next public pricing page built from it goes back to "proposed" and `noindex`. That
holds for pricing v2 only: since N-06 the public page shows plans and tokens, never the v1 module prices, so the v1
catalogue's status moves only the console's "subject to change" mark, and its save, approval and proposal dialogs say so
(BUG-0985).
owletly.com/pricing does not read the catalogue live: it is pre-rendered from the committed snapshot
`apps/site/src/pricing/catalog.snapshot.json` when the site is released, so the page compares the catalogue with the
snapshot built into the same release ("Matches these prices" / "Behind these prices", with the differing approval, tier
and pack prices, tiers and packs added or removed, bundles, per-country action tokens, yearly months, and the token
rules the page states: the plan-token rollover and the untouched-pack refund window, BUG-0982; since 2026-12-11 the page
and this card show pricing v2, `apps/ops/src/lib/publicPricing.ts`) and names the refresh flow
(`npm run pricing:snapshot`, then a site release; `kb/runbooks/web-hosting.md` §1). The page refuses what
billing's `CatalogSettings.validate` refuses before sending (an unreadable amount, a sold module without a price in a
currency, a free module with one, a bundle at 0 or dearer than its modules' sum); the server still decides and its
422 is shown as it came. Pricing v2 is checked by billing where tokens are used, not when it is saved (a mistake would
stop packs and tiers with 503 `billing_settings_invalid`), so the v2 tab refuses what `PricingSettings.validate` refuses
for what it edits (a price missing in a currency, a fee on Free start or Pay as you go, a pack without a price, a bundle
dearer than its plans, an action under one token, a plan selling only tokens dearer per token than the biggest pack) and
warns where billing only warns (a plan whose tokens cost more than the biggest pack's while it also sells features;
`apps/ops/src/lib/pricingV2.ts`). A save carries the layer version read, so a concurrent save answers 409
`settings_version_conflict` instead of overwriting (`apps/ops/src/lib/catalog.ts`).

## 10. Security and privacy

- **Access**: `/ops/v1` is platform-admin only and refuses API keys. Ops builds its own permission set: every
  `ops.*` permission, or only the `*.read` keys for `read_only_operators`. Tenant roles (for example "owner" in a
  support session) are dropped so they cannot widen ops rights. When the ops settings cannot be read at all, every
  operator is limited to the read keys (fail closed); one stale field never resets `read_only_operators`. Authz tests:
  `TestAuthzNonAdminForbidden`, `TestReadOnlyOperators`, `TestReviewStaleOpsSettingFailsSafe`.
- **Secrets**: never returned, audited or published. Masking covers nested objects, `additionalProperties`
  maps and arrays. Placeholders have a fixed length, so the length of a secret never leaks, and a tail is shown only
  for token/key secrets of 12+ characters, never for passwords, PINs or private keys. Audit before/after documents are masked, and `ops.setting.updated` carries key names
  only (D-063). Integration credentials appear only as present/absent plus a masked placeholder.
- **Tenant data reads** are audited (`ops.tenant_data.viewed`, security.md §2.2 and §10); the data is withheld when
  the audit row cannot be written.
- **Audit after side effects**: actions, job retry/cancel, replays and tenant creation finish their audit row and
  event with a context detached from the request, so a client that disconnects after the change took effect cannot
  suppress its audit trail (`TestReviewActionAuditSurvivesClientDisconnect`).
- **Knowledge base**: only `.md` and images (`png`, `jpg`, `jpeg`, `gif`, `svg`, `webp`) under `OWLETLY_KB_DIR`. Every
  path is checked lexically first: no absolute paths, backslashes, NUL or control characters, `.`/`..` segments,
  hidden segments (`.git`, `.env`) or other extensions, and percent-escapes are decoded before the check. The file is
  then opened through `os.Root`, which refuses symlink escapes at the OS level (404). Images are served with
  `X-Content-Type-Options: nosniff` and a `default-src 'none'; … sandbox` Content-Security-Policy, so an SVG cannot run script. Tests: `TestKBCleanPath`, `TestKBEndpointsAndTraversal`.
- **Two-person rule** for global kill switches (`require_incident_for_global_kill`, security.md §3.5).
- PII: none stored by ops. Incident text is operator-written and should not contain customer data.

## 11. Testing

`OWLETLY_TEST_DATABASE_URL=… go test -p 2 ./internal/modules/ops/...` runs 59 top-level tests (the `TestReview*` ones
are regression tests from the 2026-11-27 adversarial review; each failed before its fix).

- Unit (table) tests: settings schema and defaults (`TestManifestIsValidAndDefaultsSatisfySchema`,
  `TestSettingsSchemaRejects`), secrets (`TestSecretPaths`, `TestMaskValue`, `TestMaskDocHidesEverySecret`,
  `TestRestorePlaceholders*`, `TestRedactSensitive`), KB paths, kill-switch validation, enablement, incident patching,
  maintenance decision, tenant input validation.
- Integration tests (`testkit.NewDB`, full HTTP stack through `httpx.NewRouter` with Guard wired): authz (non-admin
  403, read-only operators), settings 422 problem+json with field errors, secret masking round-trip, kill switch end
  to end (engage → `/v1/<module>` 503 `module_killed` → release → 200, draft incident and timeline), maintenance mode
  (`/v1` and `/public` 503, `/ops` and health pass), tenant lifecycle (create + owner, suspend → 403
  `tenant_suspended`, reactivate), flags CRUD, actions, incidents CRUD, jobs, outbox and replay, overview, audit, KB
  traversal attempts, seed idempotency. Ops resolves `contracts` ports at call time (`Billing`, `Payments`, `ConnectOps`,
  `MetaChannels`, `MetaPrivacy`, `APIKeyDirectory`, `PrivacyOps`, `FeedbackDesk`, `Academy`, `POSDays`, `Workspace`), and
  the tests that read through them replace the real provider with a fake (`ports.Replace`): `Payments` (provider
  statuses, the operator's override, the contingency), `Billing` (revenue and payment statistics, the contingency),
  `ConnectOps`, `MetaChannels`, `MetaPrivacy` and `APIKeyDirectory` (`connect_reads_integration_test.go`), `PrivacyOps`,
  `FeedbackDesk`, `POSDays` (`pos_reads_integration_test.go`) and `Workspace` (BUG-1346: this paragraph said ops consumed
  no ports). Identity is replaced by `fakeIdentity`, a fake module that serves `POST /users` (and can be told to fail, to test the tenant
  rollback), and a `probe` module stands in for any business module behind the guard.

Bangladesh contingency (2026-12-03, `contingency_integration_test.go`, with manifest-only stand-ins of payments and billing and fake
ports): the panel (eleven switches, defaults, dormant, engaging through the flag endpoints, killed flags, a per-workspace pilot, the
workspace side with its subscription on the card rail and its Flow B providers, audited tenant read, 404 / 400); authz (anonymous 401,
tenant user 403, read-only operator reads but cannot switch or record clearance); live mode (global and per-tenant engagement refused
with the counsel warning and audited, nothing changed, switching off allowed, clearance needs a reason, then allowed with the warning in
the audit row).

POS day (2026-12-25, B5, `pos_reads_integration_test.go`, a fake `contracts.POSDays`): `TestOpsTenantPOSDay` — 503 without pos,
the reason required before pos is asked, the read audited as `pos.day` with the date and the reason, the date and branch passed
through, pos' validation passed back, an unknown workspace 404, a workspace member 403. The card: apps/ops
`src/pages/tenant/PosDayCard.test.tsx` (nothing read on opening the tenant; the read on request with the reason; the verdict,
methods and branches; the refusal without a reason; POS off) and `src/lib/posDay.test.ts`.

## 12. Known limitations and open questions

| Limitation / question | Impact | Owner | Tracking |
|---|---|---|---|
| ~~Platform passes `d.Platform.Tenancy` as `RouterConfig.Guard` and has no hook for a decorated guard.~~ **Resolved 2026-12-01**: `app.Guard` resolves the `httpx.ModuleChecker` port (§12.1). | Authenticated `/v1` traffic honours maintenance today; unauthenticated `/public` routes do so only once Platform resolves the guard from the `httpx.ModuleChecker` port (one line in `app.NewHandler`). `guard_wired` in Health shows the state. | Platform | Reported in the ops report |
| ~~`platform.audit_log` is append-only for `owletly_app`, so audit retention only counted rows.~~ **Resolved 2026-12-12** (BUG-0132): platform migration `0004_audit_prune.sql` installs `platform.prune_audit_log(cutoff timestamptz) returns bigint` (SECURITY DEFINER, never younger than 7 years); `ops.audit_retention` and `ops.enforce_audit_retention` delete through it (`TestAuditRetentionPrunes`, `TestPruneAuditLogKeepsSevenYears`). | — | Platform | BUG-0132 |
| Identity has no port for owner provisioning; ops calls identity's users API in-process. | Works and is audited by identity, but it is coupled to the HTTP contract. Swap to a `contracts.Directory.ProvisionOwner` port when it exists (only `provision.go` changes). | identity | Reported in the ops report |
| Tenant creation is three steps: tenant tx → identity owner tx → audit + `ops.tenant.created` tx. | A failed owner deletes the tenant again (also when the request itself was cancelled: the compensation and the final step use a detached context, `TestReviewTenantCompensationSurvivesCancellation`). **Crash window closed 2026-12-12 (BUG-0133):** the tenant tx also queues `ops.finish_tenant_creation` (unique per tenant, due 15 minutes later). If the process died before the announcement, the job finishes it: an owner was asked for and identity (`contracts.Workspace.Owners`) has none → the tenant is deleted like the compensation (the slug is free again); otherwise the audit row (actor `system:ops.finish_tenant_creation`, `after.recovered`, `after.requested_by`) and `ops.tenant.created` / `ops.module.disabled` are written. Announced tenants (the normal path) are left alone; the announcement locks the tenant row and skips an existing `ops.tenant.created` audit row, so a request that resumes late and the job never both announce (`tenant_recovery_integration_test.go`). A failed final step of a live request is retried by the same job. The job shows as pending in `/ops/v1/jobs` for 15 minutes after each creation. Each recovery logs a warning and counts in `ops_tenant_changes_total` (`change=created` for a finished creation, `change=creation_rolled_back` for a removed tenant). | ops | BUG-0133 |
| "Orders today" is counted from `sales.order.created` rows in `platform.outbox`, because ops may not read `sales.*`. | `ops.prune_events_buffer` with `older_than_hours` < 24 under-counts today. A `contracts.Orders` cross-tenant count would remove this. | ops / sales | — |
| `ops.reindex_kb` and `ops.invalidate_caches` act on the replica that runs them. | Other replicas converge within `kb_index_ttl_seconds` / cache TTLs. | ops | — |

### 12.1 Platform fixes from the UI review (2026-12-01)

- **Maintenance guard wired.** `app.NewHandler` now resolves the router guard from the `httpx.ModuleChecker` port
  (`app.Guard`): `/v1`, `/public` and `/hooks` all go through ops' `Guard`, so checkout pages and other public
  routes honour maintenance mode; `guard_wired` turns true on the first request. The authenticator decorator stays
  as defence in depth.
- **Port provenance.** ops wraps identity's `httpx.Authenticator` with `ports.Decorate` (not the test helper
  `ports.Replace`): `GET /ops/v1/system` lists `{"port": "httpx.Authenticator", "provider": "identity",
  "decorated_by": ["ops"]}` instead of provider `"replace"`.
- **Kill switches and in-process ports (D-064).** A killed provider refuses mutating port calls with 503
  `module_killed` (`module.Deps.RefuseIfKilled`); consumers and jobs that hit it are paused (retried, never
  dead-lettered) — see event-catalog §4.

## 13. Change history

| Date | Change | PR / ADR |
|---|---|---|
| 2026-12-25 | Beta D5a review: the export's limit counts attempts, not successes (`ops.training_exports.outcome`: `running` → `exported` · `too_large` · `failed`, the slot taken under the lock before the scan; audited `ops.training.export_failed`); the System card shows the last *exported* manifest and how many attempts of the last 24 hours ended without one. Tests `TestTrainingExportRefusedAttemptsCount`, apps/ops `TrainingExportCard.test.tsx` | §5 |
| 2026-12-25 | Beta D5 part 1: `POST /training/exports` and its ledger `GET /training/exports` (permission `ops.training_export.run`, table `ops.training_exports`, migration 0007), over the new ports `TrainingPolicy`, `ConversationTrainingSource`, `OrderTrainingSource`, `ListingTrainingSource`; the pepper `OWLETLY_TRAINING_EXPORT_PEPPER` (`config.Validate`, `gen-secrets.sh --check`); apps/ops System page card **Training data export** (a reason, the data and the manifest saved as files once, the last export from the ledger; disabled for read-only operators; sdk `ops.exportTraining`, `ops.trainingExports`). Tests: `TestTrainingExport`, `TestTrainingExportNeedsItsPepper`, `all.TestTrainingExportOnTheRealModules`; apps/ops `TrainingExportCard.test.tsx` | §5, [closer.md](closer.md) §15 |
| 2026-12-25 | `GET /system` → `ai` (beta D4): the AI profile owletly-brain runs and the committed model review behind it (`brain.DeploymentReporter`; `TestSystemShowsTheAIDeployment`); apps/ops System page → "AI model" card (`AIDeploymentCard`) | §5 |
| 2026-12-22 | `GET /billing/revenue` and `/tax-summary` (D-1675, ADR-0028): one holder — `?holder` is `lumetrix` or absent, any other value 400 `validation_failed` (a legacy account id is still the account filter); `by_holder` is one row per currency, periods follow each rail's filing zone. apps/ops Revenue page: the scope is all accounts or one settlement account, no holder toggle, no `holder` parameter sent; the issuer is labelled from the report's `holder_entity` (billing setting `issuer.legal_name`) | §5, ADR-0028 |
| 2026-12-22 | `GET /credentials` (alias `/platform-credentials`; D-1676 / CRED-2): presence of Owletly's own credentials at providers as the server environment holds them (`PlatformCredentialsView`; `TestOpsPlatformCredentialsPresence` asserts no secret value appears); apps/ops System page → Platform credentials panel; connect's app-credentials view and Meta label know `platform_env` | §5 |
| 2026-11-27 | Adversarial review: job pages at limit 200, audit/event survive client disconnects, tenant rollback survives cancellation, advisory locks for settings layers / kill switches / enablement / flags, `incident_meta` RLS (migration 0003), identity always maintenance-exempt, self-approval by email refused, stale ops setting no longer resets policy, password secrets never reveal a tail, tenant code validation, tenant job reads audited, consumed-events tenant filter, read-audit dedupe after failure, UTF-8-safe read reasons, `PUT /maintenance` requires `enabled` | review report |
| 2026-11-21 | Module implemented: every §11 endpoint plus overview, per-module events/jobs/metrics, integrations, tenant create/suspend/detail, flags CRUD, masked secrets, KB, incidents with timeline/resolve/drafts, maintenance mode, five actions, audit retention job, seed incidents | ADR-0014, ADR-0020 |
| 2026-12-01 | Payments and billing (ADR-0021): `GET /tenants/{tid}/billing`, overview `billing` block (counts, MRR per currency), payment providers in `GET /integrations` | §5 |
| 2026-12-02 | Owletly's own revenue and tax (founders' request): `GET /billing/revenue` and `GET /billing/tax-summary` (JSON and CSV), permission `ops.billing.read` (read-only operators included) | §5 |
| 2026-12-02 | Revenue by settlement account (bKash · patiHash, Nagad · patiHash, Stripe · Lumetrix) and holder entity (patiHash, Lumetrix): `account` filter, account / holder / currency / converted levels and a reconciliation row in the CSV (founders: patiHash also holds a Nagad merchant account) | §5 |
| 2026-12-01 | UI review: guard wired into the router (maintenance on `/public` and `/hooks`), `ports.Decorate` provenance, D-064 port kill switches | event-catalog §4 |
| 2026-12-05 | Reliability review: `GET /connect/connections` (every workspace, disconnected included) and `GET /tenants/{tid}/connect/connections/{cid}/order-links` (failed imports by default, audited) over `contracts.ConnectOps.OpsAllConnections` / `OpsOrderLinks`; a workspace layer's `null` for a global-only setting clears a value stored earlier and is not itself stored | §5, [connect.md](connect.md) §7.1 |
| 2026-12-05 | Owletly connect read views: `GET /connect/platforms`, `/connect/app-credentials`, `/connect/meta/data-deletions`, `/connect/privacy-reviews`, `/tenants/{tid}/connect/*`, `/tenants/{tid}/api-keys` (audited tenant reads) over the new ports `contracts.ConnectOps`, `contracts.MetaPrivacy`, `contracts.APIKeyDirectory`; settings view `global_only_paths` (schema `"x-global-only": true`, refused on a workspace layer by the settings store) | §5, [connect.md](connect.md) §7.1 |
| 2026-12-03 | Bangladesh card contingency (founders D-585 / D-586, dormant): `GET /payments/contingency` (one panel, `ops.flag.read`), the counsel gate on engaging `billing.bd_card_contingency` in live mode (422 `counsel_not_cleared`, `ops.flag.refused`), a reason required to record counsel's clearance; consumes billing's optional `CardContingencyGate` / `CardContingencyDetail` | §5, billing.md §3.10 |
| 2026-12-07 | Internal alpha (A-27, A-01): actions `ops.create_tester_workspace` (profile `team` = every module, `shop` = crm, sales, stock, books, payments, closer, checkout, shield, connect, edu; plan `alpha` through `billing.set_plan`; owner on the console access list; one-time password shown once) and `ops.add_workspace_member` (tenant scope, any role); tenant plan `alpha`; every tenant created while `OWLETLY_ALPHA=1` is flagged `metadata.alpha`. `/ops/v1` needs an operator session with two-step login when `OWLETLY_OPERATOR_MFA=required` (`403 mfa_required`) and optionally a network on `OWLETLY_OPS_ALLOWED_CIDRS` (`403 network_not_allowed`). Manifest name "Owletly ops" (B-01). Tests: `TestTesterWorkspacesAndGraduation`, `TestOpsConsoleNeedsOperatorTwoStepLogin` | [alpha runbook](../../runbooks/alpha.md) |
| 2026-12-07 | Feedback desk (A-19; phase-1 review gap): `GET /ops/v1/feedback` (status, severity, workspace, limit, cursor), `GET /feedback/{fid}`, `PATCH /feedback/{fid}` (status, assignee, BUG ref, note, notify the submitter), `GET /feedback/{fid}/screenshot` (sandboxed, `nosniff`) on notify's `contracts.FeedbackDesk`; reads `ops.incident.read`, triage `ops.incident.manage`; opening a report or screenshot is audited `ops.tenant_data.viewed` with the access reason (`feedback.go`, `TestOpsFeedbackDesk`) | §5, A-19 |
| 2026-12-11 | Review (S4): `GET /ops/v1/feedback` returned every workspace's reports in full (text, submitter name and email, page, user agent) without any audit, so the per-report audit was moot; the list now records one `ops.tenant_data.viewed` per workspace in the page (resource `notify.feedback`, no id) with the access reason (`?reason=` / `X-Ops-Reason`), deduplicated in the read-audit window; the ops team's own reports are platform data (`auditFeedbackPage`, `TestOpsFeedbackDesk`). The console's feedback page sends no reason with the list yet, so those entries carry none | |
| 2026-12-08 | Console desks for the alpha Phase 2 (§9.1, `apps/ops`): Pricing (catalogue prices per currency, founders' approval, the re-proposal rule), Billing desk (withholding reviews and Mushak-6.6 certificates, refunds), month-end rates and closing on Revenue, scheduled tax-rate changes on Tax, Connect queues (Meta reviews, assist me, dismissals, account moves, settlements) and AI-assistant sign-in, Feedback triage; no new ops endpoint | alpha-plan §5 |
| 2026-12-11 | Action tokens in ops (§9.1, `apps/ops`, ADR-0027): Pricing → Plans and tokens (the v2 `pricing` setting: tier, pack and bundle prices, plan and action tokens, the founders' approval; the public-page card compares v2), a workspace's Action tokens (ledger, grants with a second approver above 50,000, adjustments), Billing desk → Token grants, Revenue → Prepaid action tokens (deferred revenue, usage, breakage, liability); no new ops endpoint | ADR-0027 |
| 2026-12-18 | Operator override of a workspace's payment providers (BUG-0481, founders' default): `GET /integrations?tenant_id=` carries `payment_provider_override` over payments' optional `contracts.PaymentProviderOverrides`; the tenant page's Payment providers card shows it and sets or clears it through payments' tenant actions `payments.set_provider_override` / `payments.clear_provider_override` (a reason each, only providers of the workspace's country pack) | §5, §6, payments.md §15 |
| 2026-12-18 | Tax summary voids (BUG-0990, the revenue report's rule P2-08 / D-1442): `GET /billing/tax-summary` rows carry `voids`, `voided_taxable_minor`, `voided_tax_minor` and net tax subtracts voided tax; an invoice voided in a later month stays in its issue month and is reversed in the month of the void; CSV columns `voids`, `voided_taxable`, `voided_tax` inserted before `net_tax`; the ops Tax page shows a Voids column | §5, billing.md §3.7, kb/runbooks/tax.md |
| 2026-12-25 | Public beta B5: `GET /tenants/{tid}/pos/day` (audited, reason required) over pos' new port `contracts.POSDays`; apps/ops tenant page card **POS day** (read on request: reconciled or off by an amount, receipts awaiting the merchant's statement, by method and branch); SDK `ops.tenantPOSDay`. Test: `TestOpsTenantPOSDay` | [pos.md §3.1](pos.md) |
| 2026-12-25 | Public beta D6: `GET /shield/calibration` and `GET /tenants/{tid}/shield/calibration` (audited, reason required) over shield's new port `contracts.RiskCalibration`; apps/ops shield module page card **Calibration** (verdict, Brier and its skill, ECE, log loss, ROC-AUC, per band and model, the workspaces). Tests: `TestOpsShieldCalibration`, apps/ops `ShieldCalibrationCard.test.tsx` | ADR-0031 |
| 2026-12-26 | D6 review: `GET /shield/calibration` names no workspace any more — the per-workspace rows became `spread` (the workspaces counted by verdict, `contracts.CalibrationSpread`); one workspace's figures are read only through the audited `GET /tenants/{tid}/shield/calibration?reason=`. Tests: `TestOpsShieldCalibration`, shield `TestCalibrationSnapshot`, apps/ops `ShieldCalibrationCard.test.tsx` | ADR-0031 |
| 2026-12-26 | D6 second review: `GET /shield/calibration` is `suppressed` below `contracts.CalibrationMinWorkspaces` (3) workspaces with labelled orders (`combined` null, `spread` only its `workspaces`; new fields `suppressed`, `contributing`, `min_workspaces`): with one workspace the combined figures were that workspace's, and with two one audited read gave the other's. apps/ops: the card says how far the view is from the threshold. Tests: `TestOpsShieldCalibration`, shield `TestCalibrationSnapshot`, apps/ops `ShieldCalibrationCard.test.tsx` | ADR-0031 |
| 2026-12-25 | §11 names the `contracts` ports ops resolves and the fakes its tests put in their place (BUG-1346) | — |
| 2026-12-25 | Public beta C7: `contracts.Incidents` (source `module`, migration 0005), idempotent on a module's caller key since the C7 review (`source_key`, migration 0006; `TestIncidentsPortOpensOncePerKey`); the autopilot's global kill needs an incident in production; the apps/ops incident page names the module that opened an incident instead of "Opened by an operator" (`incidentSourceLabel`) and the SDK's `Incident.source` lists `module` | [pilot.md](pilot.md) §10 |

### Privacy page (beta E7, 2026-12-23)

`privacy.go`: `GET /ops/v1/privacy/closures?status=&limit=`, `GET /ops/v1/privacy/exports?limit=` (`ops.tenant.read`;
ids only, so platform data) and `POST /ops/v1/privacy/closures/{wid}/cancel {reason}` (`ops.tenant.manage`; identity
audits the operator and the ticket) over identity's `contracts.PrivacyOps`. The page shows the purges that are waiting
and why. [runbooks/privacy.md](../../runbooks/privacy.md).
