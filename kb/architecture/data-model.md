# Owletly — Data model

> **Renamed to Owletly ([ADR-0023](../adr/0023-rebrand-to-owletly.md), [ADR-0024](../adr/0024-full-rename-to-owletly.md)).** The database is `owletly` and the runtime role `owletly_app` (D-738); module schemas are named by module id, never by product. The rebrand added one schema, `edu` (owlEDU, §4.16); Owletly connect added `connect` (§4.17).

> Status: **Living** · Owner: Architecture (conventions, platform section) + each module team (its own
> section) · Created 2026-11-18 · Consolidated from the migrations and the live schema 2026-12-01 (Genesis v0.1); `payments`, `billing` and
> the pay-first tables added 2026-12-02 (v0.2 Payments, ADR-0021); tax per market, revenue reporting and shield's advance fee on payments added 2026-12-02 (v0.3, ADR-0022); the Bangladesh card contingency changed three migrations and **no table** 2026-12-03 (v0.4, ADR-0021 note); owlEDU's `edu` schema (8 tables, 2 migrations) added 2026-12-04 (v0.5, ADR-0023); Owletly connect's `connect` schema (21 tables, 12 migrations) and the Meta connect, API-key scope, marketplace and idempotency changes of other schemas added 2026-12-04 / 05 (v0.6, ADR-0025); the 2026-12-05 minor fixes added `closer.meta_api_version_warnings`, `closer.meta_data_deletions.legacy_user_hash` and the cancelled disconnect erasure (`connect.privacy_requests.cancelled_at`) and drew closer's Meta tables in §4.8; recounted 2026-12-05 after the minor fixes
> Binding rules: contract §5 and ADR-0003, ADR-0007, ADR-0008, ADR-0010, D-048. §2 documents the platform schema
> and §4 every module schema **as implemented**: 247 tables in 20 schemas, built by 177 migration files (§1 Total, which `TestDataModelSchemaMapMatchesMigrations` holds to the migration files; recounted 2026-12-25 with the RLS split checked on a migrated database; every table has a §4 row)
> (`services/core/internal/platform/migrations/` and `services/core/internal/modules/<id>/migrations/`). The tables
> below were checked against a database migrated from those files; where a module document says something else, the
> migration wins and the document is wrong.

Contents: 1 Schema map · 2 Platform schema · 3 Conventions · 4 Module schemas (as built) · 5 Cross-module
references · 6 Volume, retention and partitioning · 7 Changing the model

---

## 1. Schema map

One PostgreSQL 17 database (`pgvector/pgvector:pg17`), one schema per module plus `platform`. Extensions: `pgcrypto`,
`citext`, `pg_trgm`, `vector`, `btree_gist` (stock's price-event EXCLUDE constraint); the platform migration creates the
first four and, in dev, installs them in `template1` so throw-away test databases inherit them.

| Schema | Tables | Migrations | RLS | Notes |
|---|---:|---:|---|---|
| `platform` | 12 | 7 | none (platform records; reached only through platform APIs) | tenants, settings, flags, kill switches, outbox, inbox, jobs (0002: `rerun_payload` / `rerun_at`, coalesced re-runs), audit (0006, beta C2: actor type `agent`, its CHECK added NOT VALID; 0007 validates it in its own transaction), incidents, idempotency (0003, 2026-12-05: stored one-time secrets scrubbed, no schema change), migrations |
| `identity` | 15 | 12 | forced (7); 8 global tables without RLS: `users`, `oauth_clients`, `password_resets`, `recovery_codes`, `email_verifications`, `access_allowlist`, `signup_waitlist`, `workspace_closures` (§4.1) | users, memberships, API keys (0002: `scopes`; 0003: `created_by_key`; 0023, beta C2: agent principals), company |
| `books` | 20 | 12 | forced | ledger, documents, bank, reports cache; **country-locked tax** (0005: `taxes.country`, the `BK006` triggers, company tax registration) |
| `stock` | 25 | 7 | forced | catalog, pricing, double-entry stock ledger, purchasing; branches (0003, beta B1); reservations held past the stock for a POS register (0004, beta B3: `reservations.allow_negative`); branch transfers through transit (0005, beta B6: `transfers`, `transfer_lines`); branch prices and promotions (0006, beta B7: `branch_prices`, `price_events.branch_ids`; 0007: `pricing_state`, so a switch of branch pricing reaches the tills) |
| `crm` | 11 | 3 | forced | contacts, pipeline, timeline, order projection |
| `sales` | 10 | 12 | forced | orders (0006: channel `marketplace`, `source.marketplace` generated columns; 0012, beta D5: training `provenance` and `training_consent`), lines (with the regime's `tax_code`), history, payments, returns, online refunds |
| `checkout` | 6 | 8 | forced | signed links, submissions, pay-first online payments (0004: the Nagad method backfill function; 0007: the shopper fraud-check notice version on `consents`, D-1686; 0008: the device pseudonym on `consents`, beta D6) |
| `payments` | 9 | 12 | forced; 4 `SECURITY DEFINER` routing and sweep functions | **Flow B** (ADR-0021): provider accounts, attempts, refunds (origin `manual` for Nagad), webhook events, settlements, disputes; 0005: `sslcommerz` (the dormant Bangladesh card contingency) is a permitted provider; 0008 (2026-12-18, BUG-0481): `provider_overrides`, an operator's per-workspace narrowing of the country pack's providers; 0011 (2026-12-19, BUG-0501): `ipn_subscriptions` (bKash IPN subscription confirmations) and `attempts.provider_api` |
| `shield` | 17 | 16 | forced (12); 5 fenced tables (`network_blacklist`, `network_orders`, `network_outcomes`, `network_devices`, `hook_routes`) | assessments, verification, advance fees (now on the payments rail, 0006), parcels, **cross-tenant network** (0044: the notice version on `order_origins`, D-1686; 0045: `network_devices`, `assessments.device_hmac` and `calibration_snapshots`, beta D6; 0046: the consent's time on both device copies, D6 review; 0047: the order's `branch_id` on assessments and verifications, BUG-1460; 0048: a `port` assessment labelled from its order too, BUG-1460 review) |
| `closer` | 16 | 14 | forced (13); 1 fenced table (`channel_routes`); `meta_data_deletions` (ids, an HMAC of the user id and counters) and `meta_api_version_warnings` global, without RLS | conversations, messages, broadcasts; Meta one-click connect (0004: sessions, logins, assets, CAPI events); Meta data deletion requests (0005; 0006: `catalog_flagged`); 0007 (2026-12-05) caps stored `messaging_window_hours` at 24 (no schema change); 0013 (2026-12-25, beta D5): training `provenance` and `training_consent` on conversations and messages, and `training_consents` (the owner's opt-in) |
| `live` | 5 | 3 | forced; 1 fenced table (`video_routes`) | sessions, comments, claims |
| `pulse` | 17 | 7 | forced | ads, attribution, order economics (now with the providers' real fees), KPIs |
| `try` | 3 | 2 | forced | 3D / AR assets, share links, sessions |
| `play` | 5 | 2 | forced | campaigns, prizes, plays, vouchers |
| `connect` | 28 | 19 | forced (27); `app_credentials` global (the operator's public extras of Owletly's app per platform; the app's id and secrets are in the server `.env` since CRED-2, D-1676); 16 `SECURITY DEFINER` routing / sweep / review functions (0010: `route_account_any`, `ops_connection_rows`; 0012: `route_account_all`, `catchup_due`, `pii_retention_due`) | Owletly connect (ADR-0025): connections, sealed credentials, consent states, listing links, cursors, order links, webhook inbox, sync runs, alerts, payouts + lines, per-channel listing data, privacy requests, sourcing orders, the open platform (webhook endpoints + deliveries, listing drafts, MCP usage), landing links, listing jobs (§4.17); 0054 (2026-12-25, beta D5): training `provenance` and `training_consent` on listing drafts |
| `ops` | 2 | 7 | forced, platform-only policy | incident annotations (0005, beta C7: the source `module`, an incident a module opened through the `Incidents` port; 0006: its caller key `source_key`, one incident per module and key); the training-export ledger (0007, beta D5: `training_exports`, manifests only) |
| `edu` | 8 | 2 | forced on all 8; three **global** content tables (no `tenant_id`) with a `read_published` SELECT policy for workspaces and a `platform_all` policy gated on `app.bypass_rls` | **owlEDU** (ADR-0023): the global academy (courses, lessons, installed starter version) and per-person progress, quiz attempts, course completions, learning days and dismissed tips |
| `billing` | 20 | 15 | forced (15), except the five platform-level tables without tenant data: `invoice_sequences`, `fx_rates`, `provider_tax_rates`, `fx_proposals`, `revenue_months` | **Flow A** (ADR-0021): subscriptions, invoices, dunning, notices, webhook events; **tax and revenue** (0003, ADR-0022): credit notes, buyer tax profiles, the FX table, provider tax-rate ids; **card contingency** (0004: `subscriptions.contingency`) and **renewals waiting for 3-D Secure** (0005: `invoices.action_required_at`, `action_url`) |
| `notify` | 6 | 4 | forced on all 6; `suppressions` and `feedback_clusters` are global (no `tenant_id`) with a `platform_all` policy gated on `app.bypass_rls` | Owletly's own e-mail and SMS to owners and members, preferences, suppressions, in-app feedback and its clusters and screenshots ([modules/notify.md](modules/notify.md), §4.19) |
| `pos` | 7 | 7 | forced | **owlERP POS** (beta B3, [ADR-0029](../adr/0029-branches-branch-scoped-roles-and-pos.md)): registers, sessions, counter sales and their lines, payments and refunds, counter returns, cash movements (§4.18) |
| `pilot` | 5 | 6 | forced | **owlKEEPER autopilot** (beta track C, [ADR-0030](../adr/0030-agent-runtime-and-owner-policies.md)): the schema (0001, tasks C1/C2) and the owner policies (0002, task C3: `policies`, per catalogue action and optionally per branch, no row = off; 0003: `owner_held`, a branch row an owner or admin wrote binds the branch's managers); the proposals (0004, task C4: `proposals`, what a rule proposed from a source event, the decision and its outcome); the approvals inbox and the phone path (0005, task C5: `approvals`, one per proposal waiting for a person, and `approval_links`, each approver's signed, single-use link; one `SECURITY DEFINER` sweep function, `due_approvals`); the safety stops and the digest (0006, tasks C6/C7: `stops`, every one-tap stop and its release; the anomaly stop's pause on `policies`; `approvals.policy_by`, the maker of a two-step approval; the digest's fan-out function `digest_workspaces`); the action catalogue is code and the agent principal is identity's (`identity.api_keys.agent`) (§4.20) |
| **Total** | **247** | **177** | 212 forced · 7 fenced · 28 none | 2026-12-26 (phase-5 follow-ups review): shield's 0048 (`branch_due()` counts `port` assessments, no new table); 2026-12-26 (phase-5 follow-ups): shield's 0047 (`branch_id` on assessments and verifications, BUG-1460) and closer's 0014 (`messages.delivery_provider`, BUG-1483), no new table; 2026-12-26 (D6 review): shield's 0046 (`assessments.device_recorded_at`, `network_devices.recorded_at`, no new table); 2026-12-25 (beta D6): + `shield.network_devices` and `shield.calibration_snapshots` (shield's 0045), checkout's 0008 (the device pseudonym on `consents`, no new table); 2026-12-25 (beta D5 second review): + `closer.training_consents` (in closer's 0013); 2026-12-25 (beta D5): + `ops.training_exports` and ops' 0007; closer's 0013, sales' 0012 and connect's 0054 (training `provenance` and `training_consent`, no new table); 2026-12-25 (beta D1): checkout's 0007 and shield's 0044 (the shopper fraud-check notice version on `checkout.consents` and `shield.order_origins`, no new table); 2026-12-25 (phase 4 follow-ups, BUG-1416): notify's 0072 (`notify.messages.links`, no new table); 2026-12-25 (beta C6/C7): + `pilot.stops`, pilot's 0006 and ops' 0005 (the incident source `module`, no new table); the same day (C6/C7 review) ops' 0006 (`incident_meta.source_key`, no new table); 2026-12-25 (beta C5): + `pilot.approvals`, `pilot.approval_links` and pilot's 0005; 2026-12-25 (beta C4): + `pilot.proposals` and pilot's 0004; 2026-12-25 (beta C3): + `pilot.policies` and pilot's 0002; the same day (C3 review) pilot's 0003 (`owner_held`, no new table); 2026-12-25 (beta C1/C2): + platform 0006 (actor type `agent`) and 0007 (its CHECK validated without blocking writes), identity 0023 (agent principals) and pilot 0001 (the schema), no new table; recounted 2026-12-05 from the migration files (the 2026-12-04 rows of closer and connect were stale); 2026-12-18: + `payments.provider_overrides`, and payments' migrations 0006–0008 counted; 2026-12-19: + `payments.ipn_subscriptions`, and payments' migrations 0009–0011 counted; 2026-12-25: + `stock.branches` and stock's 0003 / 0004, + pos's 7 tables and 3 migrations (the other rows not recounted since 2026-12-19); 2026-12-25 (B5): pos's 0004–0006 counted; 2026-12-25 (B6, B7): + `stock.transfers`, `stock.transfer_lines`, `stock.branch_prices` and stock's 0005 / 0006; + `stock.pricing_state` and stock's 0007; 2026-12-25 (B9): **every row's table and migration count recounted from the migration files** (`CREATE TABLE` per schema, `.sql` files per module: 238 tables in 20 schemas, 153 files, the `notify` row added); the same day (B9 review) the RLS split was read from a database migrated from those files (`pg_class.relrowsecurity` / `relforcerowsecurity` and the policies: 204 forced, 6 fenced, 28 without RLS, 12 of them `platform`), the RLS cells of identity, shield, closer, connect and billing corrected, and §4 rows written for the 30 tables that had none (billing, identity, notify §4.19, books and sales `payment_holds`, `books.tax_rate_changes`, `connect.mcp_confirmations`); the other rows' notes were not re-checked; 2026-12-25 (phase 3b follow-ups, BUG-1347): `TestDataModelSchemaMapMatchesMigrations` (`internal/modules/all`) now compares every row's tables and migrations with the migration files and checks that the Total adds them up and that the RLS split sums to the tables |

*"Fenced"* tables have RLS **enabled but not forced and no policy**: the runtime role `owletly_app` sees and writes zero rows,
and only `SECURITY DEFINER` functions owned by the schema owner touch them (shield `net_*` and `route_*`, closer and live
`route_*`). This is how cross-tenant data (the fraud network, D-049) and tenant-less webhook routing coexist with
"every business table is RLS-protected" (ADR-0003).

Functions beyond the platform helpers (`current_tenant_id`, `enable_tenant_rls`, `touch_updated_at`,
`audit_log_immutable`): books ledger triggers (`assert_entry_balanced`, `journal_entry_guard`, `journal_line_immutable`,
`invoice_guard`, …), stock `sync_product_codes`, live `touch_rev`, plus the `SECURITY DEFINER` set above, which since ADR-0021 also
holds `payments.route_attempt`, `payments.route_account` (tenant-less provider webhooks are routed by a provider-issued id and
the function returns the tenant id only), `payments.due_tenants` (periodic sweeps) and `payments.health_counts` (counts only), and since v0.3 `shield.legacy_wallet_advances` (counts of deprecated wallet-kind advances per tenant; no amounts, no PII), and since 2026-12-19 `shield.open_advance_tenants` (the tenant ids holding an open advance, re-checked after a not-ready cap tightened on the global settings layer; BUG-1014). Two plain SQL backfill functions
are re-runnable by an operator: `payments.backfill_nagad_enabled()` and `checkout.backfill_nagad_method()` (they add Nagad to Bangladeshi workspaces that already offer bKash; each returns the number of workspaces changed). Books also gained the tax-lock triggers
`taxes_country_guard`, `invoice_lines_tax_country` and `journal_lines_tax_country` (SQLSTATE `BK006`).

```mermaid
flowchart TB
    platform["platform<br/>tenants, tenant_modules, module_settings, feature_flags,<br/>kill_switches, outbox, inbox, jobs, audit_log,<br/>incidents, idempotency_keys, schema_migrations"]
    identity["identity<br/>15 tables: users, memberships, membership_branches, api_keys, companies,<br/>oauth_*, two-step and recovery, waitlist, closures, exports"]
    books["books<br/>20 tables: ledger, invoices, payments, payment_holds, bank,<br/>reports cache, country-locked taxes, tax_rate_changes"]
    stock["stock<br/>25 tables: products, price_events, moves, quants,<br/>reservations, purchase_orders, branches, transfers,<br/>branch_prices, pricing_state"]
    crm["crm<br/>11 tables: contacts, deals, timeline, order_facts"]
    sales["sales<br/>10 tables: orders, order_lines, history, payments, payment_holds,<br/>returns, online_refunds"]
    shield["shield<br/>15 tables: assessments, verifications, shipments,<br/>advance fees on payments, network_* (cross-tenant, HMAC keyed)"]
    checkout["checkout<br/>links, submissions, online_payments"]
    payments["payments<br/>9 tables: attempts, refunds, settlements, disputes,<br/>provider_accounts, webhook_events, provider_overrides,<br/>ipn_subscriptions"]
    billing["billing<br/>20 tables: subscriptions, subscription_items, workspace_tiers, invoices,<br/>dunning_events, notifications, webhook_events, credit_notes, tax_profiles,<br/>fx_*, token_* (action tokens), revenue_months"]
    closer["closer<br/>15 tables: conversations, messages, broadcasts,<br/>Meta connect (meta_*), capi_events"]
    live["live<br/>sessions, comments, claims, code_mappings, video_routes"]
    pulse["pulse<br/>17 tables: ad spend, attribution, order_economics, daily_kpis"]
    tryx["try<br/>assets, share_links, sessions"]
    play["play<br/>campaigns, prizes, plays, vouchers"]
    ops["ops<br/>incident_meta"]
    edu["edu<br/>8 tables: courses, lessons, content_state (global),<br/>progress, quiz_attempts, course_completions, activity_days, tip_dismissals"]
    pos["pos<br/>7 tables: registers, sessions, sales, sale_lines,<br/>payments, returns, cash_movements"]
    connect["connect<br/>28 tables: connections, credentials, listing links,<br/>order links, sync runs, payouts, webhooks, privacy requests"]
    notify["notify<br/>6 tables: messages, preferences, suppressions,<br/>feedback, its clusters and screenshots"]

    identity --> platform
    books --> platform
    stock --> platform
    crm --> platform
    sales --> platform
    shield --> platform
    checkout --> platform
    closer --> platform
    live --> platform
    pulse --> platform
    tryx --> platform
    play --> platform
    ops --> platform
    payments --> platform
    billing --> platform
    edu --> platform
    pos --> platform
    connect --> platform
    notify --> platform
```

Arrows mean "has `tenant_id` of `platform.tenants`" (a declared foreign key in most modules; see §3.1 for the schemas that
enforce tenancy by RLS alone) or, for `ops.incident_meta`, `incident_id` referencing `platform.incidents`. Across the 20 schemas
there is **no** foreign key from one module's schema to another's (D-048; verified against `pg_constraint` on a database
migrated from the 50 files, 2026-12-02): modules reference each other's entities by id through ports and events, and
§5 lists every such reference.

## 2. Platform schema (implemented, `0001_platform.sql`)

Owned by Platform; accessed by platform packages and the ops module (mostly via `db.InPlatformTx`). Platform
tables are **not** RLS-enrolled (several are cross-tenant by nature); module code reaches them only through
platform APIs (`Bus`, `Jobs`, `Settings`, `Flags`, `Audit`).

| Table | Purpose | Key columns and constraints |
|---|---|---|
| `platform.schema_migrations` | applied migrations per module | PK `(module, version)`; `name`, `checksum`, `applied_at`, `duration_ms` |
| `platform.tenants` | merchants (tenants) | `id uuid` PK; `slug citext` unique (`^[a-z0-9][a-z0-9-]{1,62}$`); `name`; `status` active/suspended/archived; `country char(2)` default `BD`; `currency char(3)` default `BDT`; `timezone` default `Asia/Dhaka`; `locale` default `bn-BD`; `plan`; `metadata jsonb` |
| `platform.tenant_modules` | module enablement per tenant | PK `(tenant_id, module_id)`; `enabled`; `updated_by`, `updated_at` |
| `platform.module_settings` | settings overrides (global when `tenant_id` NULL) | unique `NULLS NOT DISTINCT (module_id, tenant_id)`; `data jsonb`; `version` (optimistic locking, recorded in shield snapshots as `settings_version`) |
| `platform.feature_flags` | flag overrides (global when `tenant_id` NULL) | unique `NULLS NOT DISTINCT (key, tenant_id)`; `enabled` |
| `platform.kill_switches` | engaged kill switches (global when `tenant_id` NULL) | unique `NULLS NOT DISTINCT (module_id, tenant_id)`; `reason`, `engaged_by`, `engaged_at`; a row exists only while engaged |
| `platform.outbox` | transactional outbox | `id` = event id; `tenant_id` (NULL for platform-wide); `type`, `source`, `subject`, `version`, `correlation_id`, `causation_id`, `data jsonb`, `occurred_at`, `next_attempt_at`, `published_at`, `attempts`, `last_error`; partial index on pending rows `(next_attempt_at, id) WHERE published_at IS NULL` |
| `platform.inbox` | consumer idempotency + dead letters | PK `(consumer, event_id)`; `status` processed/dead; `attempts`, `last_error`, `processed_at`; index on dead rows |
| `platform.jobs` | `SKIP LOCKED` job queue | `kind`, `tenant_id`, `payload jsonb`, `status` pending/running/done/failed/dead, `run_at`, `attempts`, `max_attempts` (default 10), `unique_key` (unique while pending/running/failed), `every_ms` (periodic), `locked_by`, `locked_at`, `finished_at`; **0002 (2026-12-04):** `rerun_payload jsonb` / `rerun_at` — a coalesced request (`jobs.Job.Coalesce`) that arrived while the job ran: exactly one follow-up run when it ends (done / dead) or carried by its retry (failed) |
| `platform.audit_log` | append-only audit | `actor_type` user/api_key/agent/system/platform_admin (`agent`: the autopilot's agent principal, platform `0006_audit_actor_agent.sql`, beta C2; its rows carry `request_id` `pilot:<proposal id>`; index `(actor_type, at)` for the ops filter; the widened CHECK is added `NOT VALID` and validated by `0007_audit_actor_agent_validate.sql` in its own transaction, so no scan blocks audited writes; the index build does block them for its duration, so on a large table build it first with `CREATE INDEX CONCURRENTLY IF NOT EXISTS audit_actor_type_at_idx …` and 0006 skips it), `actor_id`, `actor_name`, `action`, `resource`, `resource_id`, `before`/`after jsonb`, `ip`, `request_id`, `at`; triggers block UPDATE and TRUNCATE for everyone and DELETE for everyone but the table owner deleting rows older than 7 years with `owletly.audit_prune` on, i.e. `platform.prune_audit_log(cutoff)` (platform `0004_audit_prune.sql`, BUG-0132) |
| `platform.incidents` | ops incidents | `code` `INC-NNNN` from a sequence; `title`; `severity` sev1–sev4; `status` investigating/identified/monitoring/resolved; `module_id`, `tenant_id?`, `summary`, `timeline jsonb`, `root_cause`, `opened_by`, `opened_at`, `resolved_at`, `updated_at`; annotated by `ops.incident_meta` |
| `platform.idempotency_keys` | HTTP idempotency (24 h) | PK `(scope, key)`; `method`, `path`, `request_hash`, `status_code` (0 = in progress), `response_body bytea`, `response_headers`, `expires_at`. A response marked `httpx.NoReplay` (a one-time secret) keeps no body: `response_headers` = `{"!no-replay": "secret"}` and a repeat answers 409 (0003 scrubbed the rows stored before, 2026-12-05) |

Functions:

| Function | Purpose |
|---|---|
| `platform.enable_tenant_rls(regclass)` | checks the table has `tenant_id`; `ENABLE` + `FORCE` RLS; (re)creates policy `tenant_isolation` with `USING`/`WITH CHECK` `tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid OR current_setting('app.bypass_rls', true) = 'on'` |
| `platform.current_tenant_id()` | `nullif(current_setting('app.tenant_id', true), '')::uuid` — use in defaults/queries instead of re-deriving |
| `platform.touch_updated_at()` | `BEFORE UPDATE` trigger function that sets `updated_at = now()` |

Roles: the migration runner creates `owletly_app` (`NOLOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE`)
and grants it DML; the runtime pool runs `SET ROLE owletly_app` on every connection (dev/test). Production role
requirements: security.md §3.4 (BUG-0015).

## 3. Conventions (checklist for every module table)

| # | Rule | Detail |
|---|---|---|
| C1 | Schema = module id | `books.accounts`, `stock.products`; never write another module's schema (contract §4 rule 2) |
| C2 | Primary key | `id uuid PRIMARY KEY`, UUIDv7 generated in Go (D-022); no DB-generated ids except where a human-readable number is needed (see C12) |
| C3 | Tenant column | `tenant_id uuid NOT NULL REFERENCES platform.tenants(id)` as the **first column after `id`**; then `SELECT platform.enable_tenant_rls('<schema>.<table>');` in the same migration |
| C4 | Tenant-leading indexes | every index/unique constraint on a tenant table leads with `tenant_id` (`UNIQUE (tenant_id, sku)`, `INDEX (tenant_id, created_at DESC)`); global uniqueness on tenant data is a bug (BUG-0005) |
| C5 | Timestamps | `created_at timestamptz NOT NULL DEFAULT now()`, `updated_at timestamptz NOT NULL DEFAULT now()` + `platform.touch_updated_at()` trigger; event times explicit (`confirmed_at`, `dispatched_at`) |
| C6 | Money | `<name>_minor bigint NOT NULL` + `currency char(3) NOT NULL` on the row (ADR-0007); never `numeric(…,2)`, `real`, `double precision` or `money` for amounts; FX rates `numeric(18,8)` |
| C7 | Quantities | `numeric(18,4)`; decimal strings in the API |
| C8 | Enumerations | `text` + `CHECK (col IN (…))` (easy to extend in a forward migration), not Postgres `ENUM` types |
| C9 | JSONB | for snapshots, provider payloads, settings and flexible attributes; never for data that is filtered/joined routinely (promote to columns) |
| C10 | Soft delete | `archived_at timestamptz` only where the business needs it (catalog, contacts); history tables are never deleted; **no `ON DELETE CASCADE` from master data into history** |
| C11 | Optimistic locking | `version int NOT NULL DEFAULT 1` where concurrent edits race (orders, products, settings); `UPDATE … WHERE id = $1 AND version = $2` |
| C12 | Human-readable numbers | per-tenant sequences for invoice/order numbers (`INV-2026-000123`), allocated in-transaction from a counter table `(tenant_id, series) → next` with `SELECT … FOR UPDATE`; gapless only where law requires (invoices) |
| C13 | Cross-module references (D-048) | store the other module's id as `uuid` **without FK** plus the snapshot fields you need at that moment (name, SKU, price, address); never join across schemas |
| C14 | PII placement | raw phone/name/address only in tenant tables; cross-tenant data keyed by `phone_hmac` + `pepper_version` (ADR-0010); events and job payloads carry ids, not PII |
| C15 | Phone columns | `phone_e164 text` (normalised by `contracts.NormalizePhone`) and, where it is matched across tables, `phone_hmac text` |
| C16 | Embeddings | `embedding vector(384)`, `embedding_model text NOT NULL`, `content_hash text`; HNSW cosine index above ~10k rows (ADR-0004) |
| C17 | Idempotency | provider ids and posting refs get unique constraints (`UNIQUE (tenant_id, channel, external_id)`, `UNIQUE (tenant_id, source_module, source_ref)`) |
| C18 | Naming | snake_case, plural table names, `<thing>_id` for references, `<thing>_at` for times, `is_`/`has_` only for booleans that are not states |
| C19 | Comments | `COMMENT ON TABLE/COLUMN` for anything non-obvious; units in names (`_minor`, `_ms`, `_days`) |
| C20 | Migrations | `migrations/NNNN_description.sql` per module, forward-only, one transaction per file; expand → migrate → contract across releases (runbook migrations.md) |

### 3.1 Deviations from the checklist (as built)

| Where | Deviation | Why |
|---|---|---|
| crm (C4) | GIN indexes on `tags` and trigram on `name` do not lead with `tenant_id` | GIN cannot lead with a btree column without `btree_gist`/`btree_gin`; RLS still filters (D-080) |
| crm, play, try, live, payments (C5) | `created_at` / `updated_at` have no DB default or touch trigger; written from `Deps.Clock` | fixed-clock tests and deterministic replays (D-080) |
| stock (C13) | **intra-schema FKs are composite** `(tenant_id, x_id) → (tenant_id, id)` | FK checks bypass RLS, so a single-column FK would let a tenant reference another tenant's row by guessing its UUID |
| shield, closer, live | six tables are fenced (RLS enabled, not forced, no policy) | cross-tenant network data and tenant-less webhook routing (§1) |
| identity (C3) | `identity.users` has no `tenant_id` (a person can belong to several tenants through `memberships`) | global identity; accessed only by identity's auth code |
| books (C5) | `journal_lines` and `journal_entries` are immutable by trigger; posted invoices freeze | ADR-0008 |
| try | `try.sessions` has no FK to `try.share_links` | purging dead links must not erase the product's analytics |
| play, try (C3) | `tenant_id uuid NOT NULL` and forced RLS, but **no foreign key** to `platform.tenants` (checked on a migrated database, 2026-12-02: the other module schemas declare it on every tenant table, fenced routing tables excepted; these two do not; `edu`, added later, has none either, §4.16) | isolation is enforced by RLS alone and tenants are archived, never deleted, so no orphan can arise; the FK remains the convention (C3) and is a candidate for a forward migration in each (S4, reported with v0.2 Payments). **payments and billing** had the same gap until 2026-12-12 (BUG-0475): `payments/0007_tenant_fk` and `billing/0074_tenant_fk` add the key to every tenant table (added `NOT VALID`, then validated; a legacy orphan would leave its key `NOT VALID` with a warning, never fail the deploy), and `TestTenantTablesReferenceTenants` (`internal/modules/all`, one case per module since the compaction's R1) fails when a tenant table lacks it |
| payments, billing (C4) | Global unique indexes on provider identifiers: `payments.webhook_events (provider, event_id)`, `payments.attempts (provider, provider_ref)`, `payments.provider_accounts (provider, external_account_id)`, `billing.webhook_events (provider, event_id)`, `billing.invoices (number)` and `(provider, provider_invoice_id)`, `billing.subscriptions (rail, provider_subscription_id)` | a provider's ids are unique per provider whoever the tenant is: a replayed event, a copied Stripe account or an invoice number can never exist twice across tenants (ADR-0021; C4's "global uniqueness is a bug" targets *tenant-owned* keys, BUG-0005) |
| billing (C3) | `billing.invoice_sequences` has no `tenant_id` and no RLS | the invoice counters belong to the legal issuer / rail, not to a tenant (gapless numbers per rail and year, C12); the table holds no tenant data and is reached only inside the invoice's own transaction |
| edu (C3) | `edu.courses`, `edu.lessons` and `edu.content_state` have **no `tenant_id`** | the academy is global content written by the Owletly team and read by every workspace; access is by two policies instead of `tenant_isolation`: `read_published` (SELECT, published rows only) and `platform_all` (every command, only with `app.bypass_rls = 'on'`), so a workspace transaction can read published content and never write it (§4.16, [`modules/edu.md`](modules/edu.md) §4) |
| payments (C14) | `payments.webhook_events` keeps a SHA-256 **digest** of each body, never the payload | provider bodies hold payer details; replays re-pull the object from the provider (action `payments.replay_webhook`) |

## 4. Module schemas (as built)

Each subsection: what the migrations create, a table list (purpose, keys and constraints that matter, cross-module uuid references, RLS status) and a diagram. Column-level detail lives in the migration files; `go run ./cmd/owletly migrate status` and `make psql` (`\d+ <schema>.<table>`) show the live shape. Unique keys are listed without their leading `tenant_id` (every tenant table's unique keys are per tenant). Diagrams use the D-060 subset (flowchart): they are *not* full ER diagrams.

### 4.1 identity

**identity** — workspaces' people and keys. `identity.users` (a person signs in once and may belong to several tenants) and the person-level tables beside it — `recovery_codes`, `email_verifications`, `password_resets`, `oauth_clients` (an assistant is no workspace's), `access_allowlist`, `signup_waitlist` and `workspace_closures` (which outlives its workspace) — are global, without RLS; everything else is tenant-scoped with forced RLS. Migrations: `0001_schema.sql` to `0023` (12 files; the branch scope is 0022, beta B2; agent principals 0023, beta C2). Module doc: [`modules/identity.md`](modules/identity.md) (all 15 tables; rows for the 10 added since the alpha were written 2026-12-25).

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `identity.api_keys` | Machine credentials per tenant: SHA-256 hash of the secret plus a visible prefix; roles; scopes; `created_by` (the person); revocation. **0003 (2026-12-05):** `created_by_key` — the API key that created this one (it inherits that key's `created_by`; revoking a key revokes its descendants). **0022 (2026-12-24, beta B2):** `branch_ids uuid[]` — the branches the key is limited to (NULL = every branch; narrowed by its creator's branches on use). **0023 (2026-12-25, beta C2):** agent principals — `agent` (`pilot`: the owner-controlled autopilot), `agent_permissions text[]` (exactly what it holds), `agent_updated_at`; an agent row has no usable secret (`key_hash` `agent:…`), no role, no OAuth client and no parent key (CHECK `api_keys_agent_shape`), at most one active per workspace and agent (unique partial index), and is revoked like a key ([ADR-0030](../adr/0030-agent-runtime-and-owner-policies.md)). | unique `key_hash`; FK `created_by_key` → `api_keys`; unique `(tenant_id, agent)` while active | forced |
| `identity.companies` | The tenant's legal entity (one per tenant): legal name, BIN/VAT number, address, fiscal-year start month, time zone. | unique `tenant_id` | forced |
| `identity.membership_branches` | **0022 (2026-12-24, beta B2):** the branches a membership is narrowed to (`membership_id`, `branch_id`); no rows = every branch; owners and admins are never narrowed. `branch_id` points at `stock.branches` without a FK (another schema; checked through the Branches port). | PK (`membership_id`, `branch_id`); FK memberships (cascade) | forced |
| `identity.memberships` | A user's roles in one tenant (`roles text[]`); disabling a member sets `disabled_at`. | unique `user_id`; FK users | forced |
| `identity.users` | People who can sign in (global, one row per email; members of many workspaces). Argon2id hash, platform-admin flag. | unique `email` | none (global) |
| `identity.access_allowlist` | The console sign-in allow-list (0004, A-14): while it is on (setting `access_allowlist`, always on with `OWLETLY_ALPHA=1`) only these e-mail addresses and platform operators get a console session, and sign-up is closed; managed by operators. | PK `email` (citext) | **none** (global) |
| `identity.email_verifications` | E-mail verification links (0007): the SHA-256 digest of the token only; one use, 24 hours, for the address it was sent to. | unique `token_hash`; FK users (cascade) | **none** (global, a person's) |
| `identity.oauth_clients` | Registered OAuth clients of the MCP server (0005; RFC 7591 dynamic registration or a client ID metadata document): name, URIs, redirect URIs, grant types, auth method, a confidential client's secret digest, last use, an operator's block. | PK `client_id` | **none** (global: an assistant is no workspace's) |
| `identity.oauth_codes` | Authorization codes (0005): single use, 60 seconds, PKCE challenge, scopes and resource; digest only. Resolved in a platform transaction before the workspace is known. | PK `code_hash`; FK `api_keys`, `oauth_clients` (cascade) | forced |
| `identity.oauth_tokens` | Access and refresh tokens (0005): digest only, scopes (`mcp:read`, `mcp:write`), the one resource they are for (RFC 8707), the refresh `family_id` (a refresh token used twice revokes the family), expiry, use, revocation. | unique `token_hash`; FK `api_keys`, `oauth_clients` (cascade) | forced |
| `identity.password_resets` | Password reset links (0007): digest only, single use, 30 minutes, a newer request supersedes the older links; `requested_ip` for abuse reports. | unique `token_hash`; FK users (cascade) | **none** (global) |
| `identity.recovery_codes` | Single-use recovery codes of two-step login (0004): SHA-256 digests bound to the user. | unique `code_hash`; FK users (cascade) | **none** (global) |
| `identity.signup_waitlist` | The sign-up waiting list (0008, D-1691): one row per address left while sign-up is closed to its country or the allow-list is on (country, reason, workspace and person name, how often it was left); listed by operators only. | PK `email` (citext) | **none** (global, no workspace yet) |
| `identity.workspace_closures` | An owner's request to close and purge a workspace (0020): the slug as requested, the e-mailed confirmation's digest, the 30-day schedule, cancellation, the purge's start, end, rows deleted, the tables kept for the statutory period and why it waits. Keyed by `workspace_id`, not `tenant_id`: the row outlives the purge. | PK `workspace_id` (no FK) | **none** (outlives the tenant) |
| `identity.workspace_exports` | A workspace's data export (0020): status (pending, running, ready, failed, expired), the archive as a large object (`archive_oid`, unlinked when it expires or the workspace is purged), size, rows, modules, the signed link's expiry (finished + 24 h). | uuid ref: `requested_by` (identity user, no FK) | forced |

```mermaid
flowchart LR
    identity_api_keys["api_keys"]
    identity_companies["companies"]
    identity_memberships["memberships"]
    identity_users["users"]
    identity_memberships --> identity_users
```

*Solid arrows are intra-schema foreign keys; dashed arrows are cross-module references by uuid with no foreign key (D-048); rounded boxes are other modules' tables.*

### 4.2 books

**books** — the double-entry ledger and documents (ADR-0008). Migrations: `0001_schema` (schema), `0002_ledger` (companies, chart, journals, sequences, taxes, periods, FX, entries, lines, balance cache, rejections, triggers), `0003_documents` (invoices, payments, allocations, statements, order marks, invoice freeze trigger), `0004_review_hardening` (period-lock serialisation, no posted→draft), `0005_tax_country_lock` (2026-12-02, [ADR-0022](../adr/0022-tax-per-market-country-locked.md): tax codes carry a country, the `BK006` triggers and the `taxes_regime_code_country` CHECK, the company's tax registration, the invoice's regime snapshot and buyer tax id), …, `0045_branch` (2026-12-23, B1: `journal_entries.branch_id`, `journal_lines.branch_id` — the one branch column a trigger fills, copied from the entry like `company_id` and `entry_date` — and `invoices.branch_id`, all backfilled to the workspace's default branch), `0046_payment_statement_ref` (2026-12-25, B5: `payments.statement_ref`, the reference the merchant's statement shows, for the statement matcher). Ledger tables carry `*_minor bigint` + `currency`. Module doc: [`modules/books.md`](modules/books.md).

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `books.account_balances` | Daily debit / credit per account, a report cache maintained inside the posting transaction (`books.rebuild_report_cache` recomputes it). | 2 `_minor` columns | forced |
| `books.accounts` | Chart of accounts (code, English and Bangla name, type, subtype, parent, reconcilable); archive, never delete. | unique `(company_id, code)`; FK companies; self-FK | forced |
| `books.bank_statement_lines` | Statement lines: unmatched, reconciled or ignored; a ledger line reconciles at most one statement line. | unique `(statement_id, line_no)`; unique `journal_line_id` where journal_line_id IS NOT NULL; unique `(account_id, external_id)` where external_id <> ''; FK journal_entries, journal_lines, bank_statements; 1 `_minor` column | forced |
| `books.bank_statements` | Imported bank / wallet statements. | unique `(company_id, account_id, name)`; FK accounts, companies, journals; 2 `_minor` columns | forced |
| `books.companies` | Books configuration per legal entity: base currency, fiscal year, hard `lock_date`; **country** (= the workspace country, CHECK `^[A-Z]{2}$`) and the **tax registration**: `legal_name`, `tax_id` (BIN / ABN), `tax_status` (`''` = undeclared; a status of the country's regime), `address` (0005). | unique `tenant_id` where is_default | forced |
| `books.fiscal_periods` | Monthly periods per fiscal year with `locked_at` / `locked_by`. | unique `(company_id, starts_on)`; FK companies | forced |
| `books.fx_rates` | Exchange rates `(from, to, date) -> rate numeric(18,8)`. | unique `(from_currency, to_currency, rate_date)` | forced |
| `books.invoice_lines` | Invoice lines with account, tax and optional product id. | unique `(invoice_id, line_no)`; FK accounts, invoices, taxes; uuid refs: `product_id`; 6 `_minor` columns | forced |
| `books.invoices` | Customer invoices, credit notes, vendor bills and bill refunds (`kind`); gapless numbers; frozen once posted, **including `tax_regime`, `tax_country` and `buyer_tax_id`** (the regime the document was issued under, 0005); `branch_id` (B1: the order's branch, a credit note's origin invoice's, else the default branch). | unique `(company_id, number)`; unique `(source_module, source_ref)`; FK companies, journal_entries, accounts; self-FK; uuid refs: `contact_id`, `supplier_id`, `order_id`, `branch_id`; 5 `_minor` columns | forced |
| `books.journal_entries` | Entry header: number, date, source, state, reversal links, currency, FX rate, total, and the branch it is reported under (`branch_id`, B1; the source's, else the default branch). The unique `(source_module, source_ref)` is the posting idempotency key. | unique `(company_id, number)`; unique `(source_module, source_ref)`; unique `reversal_of`; FK companies, journals; self-FK; uuid refs: `source_id`, `branch_id`; 1 `_minor` column | forced |
| `books.journal_lines` | Entry lines (debit / credit minor, account, tax, contact), denormalised company, date and branch (`branch_id`, copied from the entry by the before-insert trigger, B1) for reports. Immutable; trigger-enforced balance (ADR-0008). | unique `(entry_id, line_no)`; FK accounts, journal_entries, taxes; uuid refs: `contact_id`, `branch_id`; 3 `_minor` columns | forced |
| `books.journals` | Journal books: sales, purchase, bank, cash, wallet, COD, misc (each with a default account). | unique `(company_id, code)`; FK accounts, companies | forced |
| `books.order_marks` | Last order status books has seen per order (makes the order handlers commutative). | uuid refs: `order_id` | forced |
| `books.payment_allocations` | Allocation of a payment or credit note to an invoice, with the transfer and exchange-difference entries. | FK invoices, journal_entries, payments; 1 `_minor` column | forced |
| `books.payments` | Payments in and out (number = entry number); unique `(method, ref)` for posted inbound payments; `statement_ref` (0046, B5): the reference the merchant's own statement shows (a counter payment's TrxID or approval code), scored by the statement matcher. | unique `(company_id, number)`; unique `(source_module, source_ref)`; unique `(method, ref)` where ref <> ''AND direction = 'inbound'AN…; FK accounts, companies, journal_entries, journals; self-FK; uuid refs: `contact_id`, `order_id`; 4 `_minor` columns | forced |
| `books.posting_rejections` | Failed posting requests kept for ops (mirrors `books.posting.rejected`). | — | forced |
| `books.sequences` | Gapless counters per series and fiscal year (row-locked by `nextNumber`, C12). | — | forced |
| `books.taxes` | Tax codes: rate in basis points, scope, inclusive flag, account, Mushak code, and the **country of the regime the code belongs to** (`country`, NOT NULL, must equal the company's: trigger `taxes_country_guard`; the built-in Bangladeshi codes only in `BD`, the Australian ones only in `AU`: CHECK `taxes_regime_code_country`). Lines can only reference a tax of their company's country (`invoice_lines_tax_country`, `journal_lines_tax_country`; reversals exempt). | unique `(company_id, code)`; FK accounts, companies | forced |
| `books.payment_holds` | Advances shield holds to refund (0043, BUG-1009): a late, duplicate or mismatching advance stays a customer advance (2310), never applied to the order's invoice nor forfeited, until shield reinstates it; keyed by what links it to the payment (`attempt:<id>`, `advance:<id>`), whichever of the hold and the money arrives first. A released hold is final. | PK `(tenant_id, ref)`; uuid ref: `order_id` | forced |
| `books.tax_rate_changes` | Statutory tax-rate changes an operator scheduled (0041, P2-11): country, code, effective date, old and new rate, source; the notice sent before the date, the switch applied on it, with the workspaces, codes and products changed or skipped; a cancellation. Platform data (a country's statute): no `tenant_id`; the per-workspace changes run in tenant transactions. | unique `(country, code, effective_from)` | forced |

```mermaid
flowchart LR
    books_account_balances["account_balances"]
    books_accounts["accounts"]
    books_bank_statement_lines["bank_statement_lines"]
    books_bank_statements["bank_statements"]
    books_companies["companies"]
    books_fiscal_periods["fiscal_periods"]
    books_fx_rates["fx_rates"]
    books_invoice_lines["invoice_lines"]
    books_invoices["invoices"]
    books_journal_entries["journal_entries"]
    books_journal_lines["journal_lines"]
    books_journals["journals"]
    books_order_marks["order_marks"]
    books_payment_allocations["payment_allocations"]
    books_payments["payments"]
    books_posting_rejections["posting_rejections"]
    books_sequences["sequences"]
    books_taxes["taxes"]
    ext_stock_products(["stock.products"])
    ext_crm_contacts(["crm.contacts"])
    ext_sales_orders(["sales.orders"])
    ext_source_modules_entity(["(source module's entity)"])
    books_accounts --> books_companies
    books_bank_statement_lines --> books_journal_entries
    books_bank_statement_lines --> books_journal_lines
    books_bank_statement_lines --> books_bank_statements
    books_bank_statements --> books_accounts
    books_bank_statements --> books_companies
    books_bank_statements --> books_journals
    books_fiscal_periods --> books_companies
    books_invoice_lines --> books_accounts
    books_invoice_lines --> books_invoices
    books_invoice_lines --> books_taxes
    books_invoice_lines -.-> ext_stock_products
    books_invoices --> books_companies
    books_invoices --> books_journal_entries
    books_invoices --> books_accounts
    books_invoices -.-> ext_crm_contacts
    books_invoices -.-> ext_sales_orders
    books_journal_entries --> books_companies
    books_journal_entries --> books_journals
    books_journal_entries -.-> ext_source_modules_entity
    books_journal_lines --> books_accounts
    books_journal_lines --> books_journal_entries
    books_journal_lines --> books_taxes
    books_journal_lines -.-> ext_crm_contacts
    books_journals --> books_accounts
    books_journals --> books_companies
    books_order_marks -.-> ext_sales_orders
    books_payment_allocations --> books_invoices
    books_payment_allocations --> books_journal_entries
    books_payment_allocations --> books_payments
    books_payments --> books_accounts
    books_payments --> books_companies
    books_payments --> books_journal_entries
    books_payments --> books_journals
    books_payments -.-> ext_crm_contacts
    books_payments -.-> ext_sales_orders
    books_taxes --> books_accounts
    books_taxes --> books_companies
```

*Solid arrows are intra-schema foreign keys; dashed arrows are cross-module references by uuid with no foreign key (D-048); rounded boxes are other modules' tables.*

### 4.3 stock

**stock** — catalog, pricing overlays and the stock ledger. Migrations: `0001_schema`, `0002_init` (every table, RLS, the codes trigger, `btree_gist`), `0003_branches` (2026-12-23, public beta track B1: `stock.branches`, the default branch of every existing tenant under `platform.default_branch_id(tenant_id)` — platform `0005_default_branch`, a UUID v3 of a fixed namespace and the tenant id, the same value as `contracts.DefaultBranchID` in Go, so books, sales and pulse backfill their `branch_id` columns without reading stock's schema — plus `warehouses.branch_id` and `operations.branch_id`, backfilled), `0004_reservation_allow_negative` (2026-12-25, track B3: `reservations.allow_negative`), `0005_branch_transfers` (2026-12-25, track B6: `transfers`, `transfer_lines`), `0006_branch_pricing` (2026-12-25, track B7: `branch_prices`, `price_events.branch_ids`, and the `price_events_no_overlap` EXCLUDE narrowed to workspace-wide events), `0007_pricing_state` (2026-12-25, track B7: `pricing_state`). Intra-schema FKs are composite on `(tenant_id, id)`. Module doc: [`modules/stock.md`](modules/stock.md).

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `stock.branch_prices` | A product's regular price at one branch, overriding its list price there (B7, flag `stock.branch_pricing`); removed prices are archived so the till's feed sees the change; `price_minor` in the product's currency. | unique `(tenant_id, branch_id, product_id)`; FK branches, products; 1 `_minor` column | forced |
| `stock.branches` | Shops, outlets and offices: the branch dimension orders, stock operations and journal lines are reported by (B1). Code, name, address, trade licence, optional BIN, phone, `opening_hours` jsonb, time zone, `is_default`, `archived_at`; one default per tenant, never archived. | unique `(tenant_id, code)`; unique `tenant_id` where is_default; CHECK (default ⇒ live); FK warehouses (`default_warehouse_id`) | forced |
| `stock.categories` | Nested product categories. | unique `code`; self-FK | forced |
| `stock.locations` | Stock-ledger nodes (one primary location per warehouse, plus virtual locations). | unique `code`; unique `warehouse_id` where is_primary; FK warehouses | forced |
| `stock.lots` | Lot / serial numbers. | unique `(product_id, code)`; FK products | forced |
| `stock.low_stock_flags` | Edge-trigger memory so a rule fires once until stock recovers. | FK products, warehouses | forced |
| `stock.moves` | Append-only double-entry stock moves (`qty > 0`, from location to location, unit cost). | FK locations, lots, operations, products; 1 `_minor` column | forced |
| `stock.operations` | Stock operations (receipt, outgoing, return, adjustment, transfer, write-off) with an idempotency key and the branch they were done for (`branch_id`, B1; filled by the writing command). | unique `idem_key` where idem_key IS NOT NULL; FK branches, warehouses | forced |
| `stock.price_events` | Festival / flash / season price overlays with a `tstzrange` period (EXCLUDE constraint prevents overlaps per scope and priority among workspace-wide events). `branch_ids uuid[]` (0006, B7): the branches a promotion is limited to, `{}` = every branch and channel; overlapping branch promotions are refused by the writing command where their branches meet. | unique `code` where archived_at IS NULL; FK categories, products; uuid refs: `branch_ids[]` (checked by the command; no element FK); 1 `_minor` column | forced |
| `stock.product_codes` | Live / chat code to product (trigger-maintained from `products.codes`). | FK products | forced |
| `stock.product_embeddings` | `vector(384)` embedding + model + content hash for hybrid search (ADR-0004). | FK products | forced |
| `stock.products` | Products, templates and variants (variants are products with `parent_id`); SKU, barcode, price, seasonal `active_months`, `version`. | unique `sku`; unique `barcode` where barcode IS NOT NULL; FK categories; self-FK; 3 `_minor` columns | forced |
| `stock.purchase_order_lines` | PO lines with unit cost and received quantity. | unique `(purchase_order_id, line_no)`; FK purchase_orders, products; 1 `_minor` column | forced |
| `stock.purchase_orders` | Purchase orders (`PO-<year>-NNNN`) to a vendor contact. | unique `number`; FK warehouses; uuid refs: `vendor_contact_id`; 1 `_minor` column | forced |
| `stock.quants` | On-hand per product x location x lot (hot rows during live sales). | FK locations, lots, products | forced |
| `stock.reorder_rules` | Replenishment rules (one per product x warehouse). | unique `(product_id, warehouse_id)`; FK products, warehouses; uuid refs: `vendor_contact_id` | forced |
| `stock.reservation_lines` | Reserved quantities pointing at the quant they hold. | FK products, quants, reservations, warehouses | forced |
| `stock.reservations` | Holds on stock with a unique `ref` per tenant and an expiry. `allow_negative` (0004, 2026-12-25, beta B3): held past the stock on hand for a POS register that sells past its stock (`contracts.ReserveRequest.AllowNegative`); its commit may take the quants below zero. | unique `ref` | forced |
| `stock.season_alerts` | One `stock.season.starting` per product x season start. | FK products | forced |
| `stock.sequences` | Human-readable number counters. | — | forced |
| `stock.pricing_state` | The branch-pricing state (flag `stock.branch_pricing`) the till's catalogue feed last served and when it last changed (B7): a switch either way makes every delta since an earlier time a full sync. One row per tenant. | PK `tenant_id` | forced |
| `stock.tenant_state` | Tick-chain bookkeeping (one row per tenant). | — | forced |
| `stock.transfer_lines` | One product of a transfer: requested, dispatched and received quantities (B6); the lots that travelled are the dispatch operation's moves. | unique `(transfer_id, line_no)`, `(transfer_id, product_id)`; FK transfers, products | forced |
| `stock.transfers` | Branch transfers through transit (B6, flag `stock.branch_transfers`): `TR-<year>-NNNN`, requested → dispatched → received, or cancelled; source and destination branch and warehouse; the operations that did the work (dispatch, receive, write-off of a short count, adjustment of a long one, return of a cancelled one). | unique `number`; FK branches (source, destination), warehouses (source, destination), operations (5) | forced |
| `stock.warehouses` | Sites; one default per tenant; every warehouse belongs to a branch (`branch_id`, B1) and each branch has one default warehouse. | unique `code`; unique `tenant_id` where is_default; FK branches | forced |

```mermaid
flowchart LR
    stock_branch_prices["branch_prices"]
    stock_branches["branches"]
    stock_categories["categories"]
    stock_locations["locations"]
    stock_lots["lots"]
    stock_low_stock_flags["low_stock_flags"]
    stock_moves["moves"]
    stock_operations["operations"]
    stock_price_events["price_events"]
    stock_pricing_state["pricing_state"]
    stock_product_codes["product_codes"]
    stock_product_embeddings["product_embeddings"]
    stock_products["products"]
    stock_purchase_order_lines["purchase_order_lines"]
    stock_purchase_orders["purchase_orders"]
    stock_quants["quants"]
    stock_reorder_rules["reorder_rules"]
    stock_reservation_lines["reservation_lines"]
    stock_reservations["reservations"]
    stock_season_alerts["season_alerts"]
    stock_sequences["sequences"]
    stock_tenant_state["tenant_state"]
    stock_transfer_lines["transfer_lines"]
    stock_transfers["transfers"]
    stock_warehouses["warehouses"]
    ext_crm_contacts(["crm.contacts"])
    stock_branch_prices --> stock_branches
    stock_branch_prices --> stock_products
    stock_branches --> stock_warehouses
    stock_locations --> stock_warehouses
    stock_lots --> stock_products
    stock_low_stock_flags --> stock_products
    stock_low_stock_flags --> stock_warehouses
    stock_moves --> stock_locations
    stock_moves --> stock_lots
    stock_moves --> stock_operations
    stock_moves --> stock_products
    stock_operations --> stock_warehouses
    stock_price_events --> stock_categories
    stock_price_events --> stock_products
    stock_product_codes --> stock_products
    stock_product_embeddings --> stock_products
    stock_products --> stock_categories
    stock_purchase_order_lines --> stock_purchase_orders
    stock_purchase_order_lines --> stock_products
    stock_purchase_orders --> stock_warehouses
    stock_purchase_orders -.-> ext_crm_contacts
    stock_quants --> stock_locations
    stock_quants --> stock_lots
    stock_quants --> stock_products
    stock_reorder_rules --> stock_products
    stock_reorder_rules --> stock_warehouses
    stock_reorder_rules -.-> ext_crm_contacts
    stock_reservation_lines --> stock_products
    stock_reservation_lines --> stock_quants
    stock_reservation_lines --> stock_reservations
    stock_reservation_lines --> stock_warehouses
    stock_season_alerts --> stock_products
    stock_transfer_lines --> stock_products
    stock_transfer_lines --> stock_transfers
    stock_transfers --> stock_branches
    stock_transfers --> stock_operations
    stock_transfers --> stock_warehouses
    stock_warehouses --> stock_branches
```

*Solid arrows are intra-schema foreign keys; dashed arrows are cross-module references by uuid with no foreign key (D-048); rounded boxes are other modules' tables.*

### 4.4 crm

**crm** — contacts, pipeline and the order projection. Migrations: `0001_schema`, `0002_init` (all tables), `0003_order_refunds` (customer-return refunds). Module doc: [`modules/crm.md`](modules/crm.md).

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `crm.activities` | Calls, notes, tasks, meetings and messages on a contact or deal. | unique `source_ref` where source_ref IS NOT NULL; FK contacts, deals; uuid refs: `user_id` | forced |
| `crm.channel_identities` | PSID / IGSID / wa_id mapped to a contact, with the last profile. | unique `(channel, external_id)`; FK contacts | forced |
| `crm.contacts` | People and companies: normalised phone, `phone_hmac`, tags, addresses, lifecycle, stats, latest risk; merged duplicates stay as tombstones (D-072). | unique `phone_e164` where phone_e164 IS NOT NULL; self-FK; uuid refs: `owner_user_id`; 1 `_minor` column | forced |
| `crm.deal_stage_history` | Append-only record of every deal stage move. | FK deals, stages | forced |
| `crm.deals` | B2B / wholesale opportunities (`value_minor` + currency); unique `source_ref` makes automated deals idempotent. | unique `source_ref` where source_ref IS NOT NULL; FK contacts, pipelines, stages; uuid refs: `owner_user_id`; 1 `_minor` column | forced |
| `crm.order_facts` | Projection of `sales.order.*` events and imported history; contact stats are recomputed from it (D-068). | FK contacts; 1 `_minor` column | forced |
| `crm.order_refunds` | Customer-return refunds (`sales.return.refunded`), subtracted from lifetime value once per return. | uuid refs: `order_id`; 1 `_minor` column | forced |
| `crm.pipelines` | Deal pipelines (one default per tenant). | unique `lower(name)` where archived_at IS NULL | forced |
| `crm.segments` | Saved audience rules (D-076). | unique `lower(name)` | forced |
| `crm.stages` | Kanban columns of a pipeline. | unique `(pipeline_id, lower(name))` where archived_at IS NULL; FK pipelines | forced |
| `crm.timeline_events` | System facts on a contact (orders, risk, merges, conversations, quotes, deals); unique `dedupe_key` is consumer idempotency (D-075). | unique `dedupe_key` where dedupe_key IS NOT NULL; FK contacts | forced |

```mermaid
flowchart LR
    crm_activities["activities"]
    crm_channel_identities["channel_identities"]
    crm_contacts["contacts"]
    crm_deal_stage_history["deal_stage_history"]
    crm_deals["deals"]
    crm_order_facts["order_facts"]
    crm_order_refunds["order_refunds"]
    crm_pipelines["pipelines"]
    crm_segments["segments"]
    crm_stages["stages"]
    crm_timeline_events["timeline_events"]
    ext_identity_users(["identity.users"])
    ext_sales_orders(["sales.orders"])
    crm_activities --> crm_contacts
    crm_activities --> crm_deals
    crm_activities -.-> ext_identity_users
    crm_channel_identities --> crm_contacts
    crm_contacts -.-> ext_identity_users
    crm_deal_stage_history --> crm_deals
    crm_deal_stage_history --> crm_stages
    crm_deals --> crm_contacts
    crm_deals --> crm_pipelines
    crm_deals --> crm_stages
    crm_deals -.-> ext_identity_users
    crm_order_facts --> crm_contacts
    crm_order_refunds -.-> ext_sales_orders
    crm_stages --> crm_pipelines
    crm_timeline_events --> crm_contacts
```

*Solid arrows are intra-schema foreign keys; dashed arrows are cross-module references by uuid with no foreign key (D-048); rounded boxes are other modules' tables.*

### 4.5 sales

**sales** — the order state machine's storage. Migrations: `0001_schema`, `0002_orders`, `0003_refunds_erasure` (payment kind `refund`, `pii_erasure_requested_at` / `pii_erased_at`), `0004_online_payments` (`sales.online_refunds`; money captured through `payments` needs no schema change, it is recorded in `order_payments` under `payments:*` dedupe keys), `0005_tax_codes` (2026-12-02: `order_lines.tax_code`), …, `0011_branch` (2026-12-23, B1: `orders.branch_id`, backfilled to the workspace's default branch, `platform.default_branch_id`). Applied in shared environments: never edit, add the next number. Module doc: [`modules/sales.md`](modules/sales.md).

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `sales.number_series` | Per-tenant counters for order (`SO-YYYY`) and return (`RET-YYYY`) numbers. | unique `series` | forced |
| `sales.order_lines` | Priced lines with snapshots (sku, name, variant template, unit price and cost, discounts, VAT, **`tax_code`** = the workspace regime's rate code the line was priced with: `VAT15`, `GST10`, `NO_TAX`…; `''` on rows priced before 0005, price rule, pre-order). | unique `(order_id, "position")`; FK orders; uuid refs: `product_id`, `parent_product_id`, `warehouse_id`; 7 `_minor` columns | forced |
| `sales.online_refunds` | Refunds sales asked `payments` for when a return of an order paid online is refunded (one per return and attempt; job `sales.refund_online_payment`; status requested, pending, succeeded, failed). | unique `(return_id, attempt_id)`; FK returns; uuid refs: `attempt_id`, `refund_id`; 2 `_minor` columns | forced |
| `sales.order_payments` | Money applied to an order: prepaid, advance fees, books payments, online payments (`payments:<attempt>`, `payments:refund:<id>`, `payments:dispute:<id>`) and refunds; unique `dedupe_key` is consumer idempotency. | unique `dedupe_key`; FK orders; 1 `_minor` column | forced |
| `sales.order_status_history` | Every transition (from, to, reason, actor, forced, at). | FK orders | forced |
| `sales.orders` | The order: status (contract §7 state machine), customer snapshot incl. raw phone, address, money, risk, courier, reservation ref, voucher, invoice link, lifecycle timestamps, `version`, and the branch it was taken for (`branch_id`, B1; `stock.branches`, no FK, denormalised by the create command). A counter sale of owlERP POS carries `source.pos_sale_id` (jsonb, 2026-12-25, B3; no migration). Training `provenance` (`contracts.OrderProvenance`: `owletly`, `meta`, `whatsapp` or the platform it was imported from) and `training_consent` (`never` / `withheld` / `granted`, CHECK: consent only on `owletly` rows), written once at insert (0012, beta D5). | unique `number`; unique `idempotency_key` where idempotency_key IS NOT NULL; uuid refs: `contact_id`, `risk_assessment_id`, `reservation_ref`, `gift_product_id`, `invoice_id`, `branch_id`; 12 `_minor` columns | forced |
| `sales.peer_modules` | Other modules' per-tenant enablement mirrored from `ops.module.enabled` / `disabled` (D-081). | unique `module_id` | forced |
| `sales.return_lines` | Lines of a return with refund amount. | unique `(return_id, order_line_id)`; FK order_lines, returns; uuid refs: `product_id`; 1 `_minor` column | forced |
| `sales.returns` | Customer RMAs and courier returns. | unique `number`; unique `order_id` where origin = 'courier'; FK orders; 1 `_minor` column | forced |
| `sales.payment_holds` | Advance money shield holds to refund (0007, BUG-1009): its payment rows count in neither `paid_minor` nor `due_minor` (the order's `held_minor` shows them) until shield reinstates it; keyed as books' (`attempt:<id>`, `advance:<id>`; `order_payments.hold_ref`). | PK `(tenant_id, ref)`; FK orders | forced |

```mermaid
flowchart LR
    sales_number_series["number_series"]
    sales_online_refunds["online_refunds"]
    sales_order_lines["order_lines"]
    sales_order_payments["order_payments"]
    sales_order_status_history["order_status_history"]
    sales_orders["orders"]
    sales_peer_modules["peer_modules"]
    sales_return_lines["return_lines"]
    sales_returns["returns"]
    ext_stock_products(["stock.products"])
    ext_stock_warehouses(["stock.warehouses"])
    ext_crm_contacts(["crm.contacts"])
    ext_shield_assessments(["shield.assessments"])
    ext_stock_reservations(["stock.reservations"])
    ext_books_invoices(["books.invoices"])
    ext_payments_attempts(["payments.attempts"])
    ext_payments_refunds(["payments.refunds"])
    sales_online_refunds --> sales_returns
    sales_online_refunds -.-> ext_payments_attempts
    sales_online_refunds -.-> ext_payments_refunds
    sales_order_lines --> sales_orders
    sales_order_lines -.-> ext_stock_products
    sales_order_lines -.-> ext_stock_warehouses
    sales_order_payments --> sales_orders
    sales_order_status_history --> sales_orders
    sales_orders -.-> ext_crm_contacts
    sales_orders -.-> ext_shield_assessments
    sales_orders -.-> ext_stock_reservations
    sales_orders -.-> ext_stock_products
    sales_orders -.-> ext_books_invoices
    sales_return_lines --> sales_order_lines
    sales_return_lines --> sales_returns
    sales_return_lines -.-> ext_stock_products
    sales_returns --> sales_orders
```

*Solid arrows are intra-schema foreign keys; dashed arrows are cross-module references by uuid with no foreign key (D-048); rounded boxes are other modules' tables.*

### 4.6 checkout

**checkout** — public order links and pay-first checkout. Migrations: `0001_schema`, `0002_links`, `0003_online_payments` (`checkout.online_payments`; `submissions.payment_method` bounded to 40 characters), `0004_nagad_method` (2026-12-02: function `checkout.backfill_nagad_method()`; no table change), `0005_nagad_subscriptions_only` (2026-12-07, D-1120: function `checkout.remove_nagad_method()`; no table change), `0006_shop_site` (2026-12-19, BUG-0600: `shop_details`, `shop_policies`, `consents`, the shop's own content on its pages; [checkout.md §3.7](modules/checkout.md)). Module doc: [`modules/checkout.md`](modules/checkout.md).

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `checkout.links` | Signed, expiring, revocable public links (order confirmation, live checkout, advance fee, order status); prefilled cart and source as jsonb; only the token hash is stored. | unique `token_hash`; self-FK; uuid refs: `order_id`, `contact_id`, `reservation_ref`; 1 `_minor` column | forced |
| `checkout.online_payments` | Pay-first state machine, one row per order a shopper chose to pay online: the draft order and its stock hold, provider, method (`bkash` / `nagad` / `card`), amount, state (awaiting_payment, paid, failed, cod_fallback, needs_review, cancelled), current attempt number and id (payments ids; no card data, no PII). | unique `order_id`; FK links; uuid refs: `order_id`, `reservation_ref`, `attempt_id`, `paid_attempt_id`; 1 `_minor` column | forced |
| `checkout.submissions` | Every submit attempt, accepted or rejected, with the lines and prices shown (no name, phone or street). | unique `link_id` where outcome <> 'rejected'; FK links; uuid refs: `order_id` | forced |
| `checkout.shop_details` | The seller as its checkout pages present it (BUG-0600): legal name, business address, phone and e-mail, `''` = not given (the console's setup checklist). The trading name stays in checkout's settings and the registration number in shield's. | PK `tenant_id` (one row per workspace) | forced |
| `checkout.shop_policies` | Every published version of the shop's terms, refund and return, privacy and delivery policies (`kind`, `version`, `body` ≤ 20 000, `source` own / template / withdrawn, who published it). Append-only: the current policy is the highest version unless it is a withdrawal (empty body). | PK `(tenant_id, kind, version)` | forced |
| `checkout.consents` | A shopper's consent to the shop's published policies before paying online (the unchecked checkbox): the versions agreed to as jsonb `[{kind, version}]`, `context` (`checkout_submit` with its submission and order, `advance_pay` with the order), payment method, IP and user agent. **2026-12-25 (0007, D-1686):** `network_notice_version`, the shopper fraud-check notice the page showed (`''` none); a checkout consent is now written for every order whose page showed it, with `[]` policies when there was nothing to agree to. shield reads it through `contracts.ShopperNotices`. The dispute record: a link with a consent is never purged. | FK links, submissions; uuid refs: `order_id`; indexes `(tenant_id, link_id, created_at desc)`, `(tenant_id, order_id)`, `(tenant_id, order_id) WHERE network_notice_version <> ''`, `(created_at) WHERE device_hmac <> ''`; **2026-12-25 (0008, beta D6):** `device_hmac`, the device pseudonym under a notice that names it, only for a workspace with `shield.device_reuse` on (`''` none, blanked after 30 days or at once when the order's contact is erased) | forced |

```mermaid
flowchart LR
    checkout_links["links"]
    checkout_online_payments["online_payments"]
    checkout_submissions["submissions"]
    checkout_shop_details["shop_details"]
    checkout_shop_policies["shop_policies"]
    checkout_consents["consents"]
    ext_sales_orders(["sales.orders"])
    ext_crm_contacts(["crm.contacts"])
    ext_stock_reservations(["stock.reservations"])
    ext_payments_attempts(["payments.attempts"])
    checkout_links -.-> ext_sales_orders
    checkout_links -.-> ext_crm_contacts
    checkout_links -.-> ext_stock_reservations
    checkout_online_payments --> checkout_links
    checkout_online_payments -.-> ext_sales_orders
    checkout_online_payments -.-> ext_stock_reservations
    checkout_online_payments -.-> ext_payments_attempts
    checkout_submissions --> checkout_links
    checkout_submissions -.-> ext_sales_orders
    checkout_consents --> checkout_links
    checkout_consents --> checkout_submissions
    checkout_consents -.-> ext_sales_orders
```

*Solid arrows are intra-schema foreign keys; dashed arrows are cross-module references by uuid with no foreign key (D-048); rounded boxes are other modules' tables.*

### 4.7 shield

**shield** — risk, verification, advance fees, parcels and the cross-tenant fraud network (D-049). Migrations: `0001_schema`, `0002_core` (all tables and the `SECURITY DEFINER` network functions), `0003_review_fixes` (`wallet_payments`, refund claims, `min_merchants >= 2`), `0004_review2_fixes` (report status `expired`), `0005_prepayment` (prepaid-order support), `0006_payments_rail` (2026-12-02, ADR-0021 step 4: the advance fee moves onto the payments integration; `advance_payment_attempts`; `legacy_wallet_advances()`). Module doc: [`modules/shield.md`](modules/shield.md).

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `shield.advance_payments` | Advance-fee attempts: **`rail`** (`payments`, the default since 0006, or `wallet` = deprecated, in-flight rows), provider (empty until the shopper chooses, on the payments rail), amount, payment URL, link, status, transaction id, refunds, unallocated flag, **`payment_attempt_id`** (the current `payments.attempts` id; unique per tenant) and the **refund clock** (`refund_due_at`, `refund_due_reason`). | unique `(order_id, attempt)`; unique `(provider, provider_payment_id)`; unique `(provider, trx_id)`; unique `(tenant_id, payment_attempt_id)`; FK verifications; uuid refs: `order_id`, `payment_attempt_id` (payments); 3 `_minor` columns | forced |
| `shield.advance_payment_attempts` | Every `contracts.Payments` attempt created for an advance attempt (`seq` 1, 2, …: a closed attempt is followed by a new one when the shopper retries or switches provider); a capture of any of them is found and applied, never dropped. | unique `(tenant_id, payment_attempt_id)`; unique `(tenant_id, advance_id, seq)`; FK advance_payments; uuid refs: `order_id`, `payment_attempt_id` (payments) | forced |
| `shield.assessments` | One row per SRS-2 assessment (a re-assessment writes a new row) with reasons, inputs snapshot and override fields. **2026-12-25 (0045, beta D6):** `device_hmac`, the order's device pseudonym where `shield.device_reuse` is on (`NULL` none). **2026-12-26 (0046, D6 review):** `device_recorded_at`, when checkout's consent recorded it (the order being taken; required with `device_hmac`): both are blanked 30 days after that, not after the assessment, so a re-assessment's copy goes the same day as the first. | uuid refs: `order_id`, `contact_id`; 2 `_minor` columns; indexes `(tenant_id, device_hmac, placed_at) WHERE device_hmac IS NOT NULL`, `(device_recorded_at) WHERE device_hmac IS NOT NULL` | forced |
| `shield.calibration_snapshots` | **2026-12-25 (0045, beta D6).** One row per workspace and UTC day: the calibration sums of fraud-scoring §9 (labelled, refused, Σp, Σ(p − y)², Σ log loss, ten bins, per decision band, per model version, a 100-bin histogram of p); aggregates only, no order or phone. | unique `(tenant_id, day)` | forced |
| `shield.blacklist_reports` | The merchant's own view of reports it filed to the network blacklist. | unique `phone_hmac` where status = 'active'; uuid refs: `order_id`, `contact_id` | forced |
| `shield.courier_history_cache` | Courier customer-history lookups per `phone_hmac` (TTL setting). | unique `(phone_hmac, provider)` | forced |
| `shield.hook_routes` | Provider reference to tenant routing for courier / wallet webhooks. | — | enabled, no policy (SECURITY DEFINER only) |
| `shield.local_outcomes` | Merchant-local outcome ledger projected from sales events (fraud-scoring §3.3). | unique `order_id`; uuid refs: `order_id`, `contact_id` | forced |
| `shield.order_origins` | **2026-12-07 (0008, P2v).** Provenance of each order shield learned from: `origin` (Owletly or the platform id; unknown), `network` (may reach the network), who classified it, network rows withdrawn. **2026-12-25 (0044, D-1686):** `notice_version`, the shopper fraud-check notice the order was taken under (`''` none: never shared; rows before 0044 lost their network flag). | PK `(tenant_id, order_id)`; uuid ref `order_id` | forced |
| `shield.network_blacklist` | Cross-tenant verified blacklist reports (HMAC keys only). | unique `(contributor_hmac, phone_hmac)` where status = 'active' | enabled, no policy (SECURITY DEFINER only) |
| `shield.network_orders` | Cross-tenant order sightings keyed by `order_key` (velocity signals). | unique `order_key` | enabled, no policy (SECURITY DEFINER only) |
| `shield.network_devices` | **2026-12-25 (0045, beta D6).** Cross-tenant device sightings: device, phone and contributor pseudonyms and the placement time of orders that may reach the network (DEVICE_REUSE, fraud-scoring §3.8). **2026-12-26 (0046):** `recorded_at`, when checkout's consent recorded the pseudonym; deleted 30 days after the earliest of `recorded_at`, the placement and the row. | unique `order_key` | enabled, no policy (SECURITY DEFINER only) |
| `shield.network_outcomes` | Cross-tenant outcome history keyed by `phone_hmac` + `contributor_hmac` (D-049); no PII, no tenant ids. | unique `order_key` | enabled, no policy (SECURITY DEFINER only) |
| `shield.shipments` | Courier parcels with events, COD, delivery / return / COD fees and payout (settlement) data. | unique `(courier, tracking_code)`; unique `(order_id, attempt)`; unique `order_id` where status <> 'cancelled'; uuid refs: `order_id`; 5 `_minor` columns | forced |
| `shield.verifications` | Verification state machine per order (fraud-scoring §10). | unique `order_id`; FK assessments; uuid refs: `order_id`, `contact_id` | forced |
| `shield.voice_calls` | Voice-confirmation call attempts: provider call id, script, DTMF, transcript, corrected address. | unique `(order_id, attempt)`; unique `(provider, provider_call_id)`; FK verifications; uuid refs: `order_id` | forced |
| `shield.wallet_payments` | Every wallet payment created for an advance attempt (switching bKash / Nagad keeps the earlier payment findable). | unique `(provider, provider_payment_id)`; FK advance_payments; uuid refs: `order_id`; 1 `_minor` column | forced |

```mermaid
flowchart LR
    shield_advance_payments["advance_payments"]
    shield_advance_payment_attempts["advance_payment_attempts"]
    shield_assessments["assessments"]
    shield_blacklist_reports["blacklist_reports"]
    shield_courier_history_cache["courier_history_cache"]
    shield_hook_routes["hook_routes"]
    shield_local_outcomes["local_outcomes"]
    shield_network_blacklist["network_blacklist"]
    shield_network_orders["network_orders"]
    shield_network_outcomes["network_outcomes"]
    shield_shipments["shipments"]
    shield_verifications["verifications"]
    shield_voice_calls["voice_calls"]
    shield_wallet_payments["wallet_payments"]
    ext_sales_orders(["sales.orders"])
    ext_crm_contacts(["crm.contacts"])
    shield_advance_payments --> shield_verifications
    shield_advance_payments -.-> ext_sales_orders
    shield_assessments -.-> ext_sales_orders
    shield_assessments -.-> ext_crm_contacts
    shield_blacklist_reports -.-> ext_sales_orders
    shield_blacklist_reports -.-> ext_crm_contacts
    shield_local_outcomes -.-> ext_sales_orders
    shield_local_outcomes -.-> ext_crm_contacts
    shield_shipments -.-> ext_sales_orders
    shield_verifications --> shield_assessments
    shield_verifications -.-> ext_sales_orders
    shield_verifications -.-> ext_crm_contacts
    shield_voice_calls --> shield_verifications
    shield_voice_calls -.-> ext_sales_orders
    shield_wallet_payments --> shield_advance_payments
    shield_advance_payment_attempts --> shield_advance_payments
    shield_wallet_payments -.-> ext_sales_orders
```

*Solid arrows are intra-schema foreign keys; dashed arrows are cross-module references by uuid with no foreign key (D-048); rounded boxes are other modules' tables.*

### 4.8 closer

**closer** — the AI sales agent's conversations and Meta one-click connect. Migrations: `0001_schema`, `0002_core` (tables + routing functions), `0003_route_stats` (stats for `Health`), `0004_meta_connect`, `0005_meta_data_deletion`, `0006_meta_catalog_review`, `0007_messaging_window_cap` (settings data only, no table), `0008_meta_user_hash_key` and `0009_meta_api_versions` (2026-12-05 minor fixes). 15 tables. Module doc: [`modules/closer.md`](modules/closer.md); Meta: [`integrations/meta.md`](integrations/meta.md).

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `closer.agent_state` | Tenant-wide AI pause and the brain-degraded latch (one row per tenant). | unique `tenant_id` | forced |
| `closer.broadcast_recipients` | Per-contact outcome of a broadcast. | unique `(broadcast_id, contact_id)`; FK broadcasts; uuid refs: `contact_id` | forced |
| `closer.broadcasts` | Opt-in campaigns (manual, season re-engagement drafts) with audience rules. | unique `source_ref` where source_ref IS NOT NULL; uuid refs: `segment_id` | forced |
| `closer.channel_accounts` | Connected Meta page, Instagram account or WhatsApp number; mirrored into `channel_routes`. | unique `(channel, account_id)` | forced |
| `closer.channel_routes` | Provider account to tenant routing for tenant-less Meta webhooks (cross-tenant by design). | — | enabled, no policy (SECURITY DEFINER only) |
| `closer.conversations` | Chat threads: channel, stage, agent memory, attribution, `turn_lease_until` (serialises agent turns without holding locks across I/O). Training `provenance` (`owletly` for the sandbox only, `meta` / `whatsapp` otherwise; CHECK: never `owletly` outside the sandbox) and `training_consent` (0013, beta D5). | unique `(channel, account_id, external_thread_id)`; uuid refs: `contact_id`, `assignee_user_id`, `order_id` | forced |
| `closer.messages` | Chat messages (PII: customer text); unique inbound provider message id, unique AI reply per inbound; not published per item (D-063); retention `message_retention_days`. Training `provenance` (the conversation's, or `model:<writer>` for an AI reply a model Owletly does not run wrote, `model:api` for a "human" message no signed-in person sent) and `training_consent`, consented when the workspace was opted in as it was written (0013, beta D5). | unique `(channel, provider_message_id)` where direction = 'in'AND provider_message…; unique `reply_to_message_id` where sender = 'ai'AND reply_to_message_id…; unique `idempotency_key` where idempotency_key IS NOT NULL; FK conversations; uuid refs: `sender_user_id` | forced |
| `closer.purchases` | Past buyers projected from `sales.order.*` for re-engagement audiences. | unique `(order_id, product_id)`; uuid refs: `contact_id`, `order_id`, `product_id`, `parent_product_id`, `category_id` | forced |
| `closer.quick_replies` | Canned answers by shortcut. | unique `shortcut` | forced |
| `closer.training_consents` | **0013 (beta D5).** The owner's consent to the training-data programme (terms of service §9.6): `opted_in`, `updated_by`; one row per workspace, written only by `PUT /v1/closer/training-consent` with its audit row (not a module setting, so ops' settings writes cannot opt a workspace in). No row = not opted in. | PK `tenant_id` | forced |
| `closer.meta_sessions` | **0004 (Meta one-click connect).** A pending Facebook Login / WhatsApp Embedded Signup attempt: SHA-256 of the state, kind, 15 minutes, single use. | unique state hash | forced |
| `closer.meta_logins` | **0004.** A Meta login (a Facebook Login for Business grant or a WhatsApp business token): external id, name, sealed token, hint, scopes, expiry, status. Erased (name, id, token) by a data deletion request. | uuid refs: `tenant_id` | forced |
| `closer.meta_assets` | **0004.** A connected Page, Instagram account or WhatsApp number of a login: sealed token / PIN, token expiry and validity, subscribed fields and subscription state, WhatsApp registration state. | FK `meta_logins`; uuid refs: `channel_account_id` | forced |
| `closer.capi_events` | **0004.** Conversions API events: event id, kind, status, attempts (hashed customer data is computed at send time, never stored). | uuid refs: `order_id`, `conversation_id` | forced |
| `closer.meta_data_deletions` | **0005 (Meta data deletion / deauthorize callbacks), global.** One request per confirmation code: kind, an HMAC of the Facebook user id (never the id), status, targets (workspace + login ids), counters; **0006 (2026-12-05):** `catalog_flagged` — the person's Meta catalog connections (connect) flagged for an operator's review. **0008 (2026-12-05 minor fixes):** `user_hash` is keyed with `OWLETLY_PII_PEPPER` (purpose label `owletly:meta:user:v1`), no longer the Meta app secret; `legacy_user_hash` keeps the app-secret-keyed hash of the request (catalogs connected before; rows written before 0008 hold the legacy hash in both columns). Listed by ops at `GET /ops/v1/connect/meta/data-deletions`. | unique `confirmation_code`; index `(user_hash, requested_at)` | none (no tenant data rows; platform transactions only) |
| `closer.meta_api_version_warnings` | **0009 (2026-12-05 minor fixes), global.** Meta API version expiry warnings already announced by the daily job `closer.meta_api_versions`: version, family (graph \| marketing), threshold (90, 30, 7, 0 = expired), expiry date, whether Meta announced it or Owletly estimated it, days left, the settings that use it (names and workspace counts, never tenant ids), when. One row per threshold → one `closer.meta_api_version.expiry_warned` event. | primary key `(version, family, threshold, expires_on)` | none (no tenant data) |

```mermaid
flowchart LR
    closer_agent_state["agent_state"]
    closer_broadcast_recipients["broadcast_recipients"]
    closer_broadcasts["broadcasts"]
    closer_channel_accounts["channel_accounts"]
    closer_channel_routes["channel_routes"]
    closer_conversations["conversations"]
    closer_messages["messages"]
    closer_purchases["purchases"]
    closer_quick_replies["quick_replies"]
    closer_training_consents["training_consents"]
    closer_meta_sessions["meta_sessions"]
    closer_meta_logins["meta_logins"]
    closer_meta_assets["meta_assets"]
    closer_capi_events["capi_events"]
    closer_meta_data_deletions["meta_data_deletions (global)"]
    closer_meta_api_version_warnings["meta_api_version_warnings (global)"]
    ext_connect_connections(["connect.connections"])
    ext_crm_contacts(["crm.contacts"])
    ext_crm_segments(["crm.segments"])
    ext_identity_users(["identity.users"])
    ext_sales_orders(["sales.orders"])
    ext_stock_products(["stock.products"])
    ext_stock_categories(["stock.categories"])
    closer_broadcast_recipients --> closer_broadcasts
    closer_broadcast_recipients -.-> ext_crm_contacts
    closer_broadcasts -.-> ext_crm_segments
    closer_conversations -.-> ext_crm_contacts
    closer_conversations -.-> ext_identity_users
    closer_conversations -.-> ext_sales_orders
    closer_messages --> closer_conversations
    closer_messages -.-> ext_identity_users
    closer_purchases -.-> ext_crm_contacts
    closer_purchases -.-> ext_sales_orders
    closer_purchases -.-> ext_stock_products
    closer_purchases -.-> ext_stock_categories
    closer_meta_assets --> closer_meta_logins
    closer_meta_assets --> closer_channel_accounts
    closer_capi_events -.-> ext_sales_orders
    closer_capi_events -.-> closer_conversations
    closer_meta_data_deletions -. matches by user hash .-> ext_connect_connections
```

*Solid arrows are intra-schema foreign keys; dashed arrows are cross-module references by uuid with no foreign key (D-048) — and, inside closer, `capi_events.conversation_id` (a uuid reference without a foreign key) and the Meta user hash a data deletion request matches against `connect.connections.meta_user_hash` (a value, not a key); rounded boxes are other modules' tables. `meta_sessions` and `meta_logins` reference only `platform.tenants` (not drawn); `meta_data_deletions` and `meta_api_version_warnings` are global.*

### 4.9 live

**live** — live-sale sessions, comments and stock locks. Migrations: `0001_schema`, `0002_core` (tables, `touch_rev`, `due_claim_tenants`, `health_counts`, routing functions). Module doc: [`modules/live.md`](modules/live.md).

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `live.claims` | Timed stock locks taken from comments (`reservation_ref = live:<comment_id>`); `checkout_url` is a bearer secret cleared when the claim leaves `locked`. | unique `comment_id`; unique `reservation_ref`; unique `(session_id, author_external_id, product_id)` where status = ANY ARRAY['locked', 'ordere…; FK comments, sessions; uuid refs: `contact_id`, `product_id`, `reservation_ref`, `reservation_id`, `link_id` …; 2 `_minor` columns | forced |
| `live.code_mappings` | Featured products per session, keyed by the code viewers type. | unique `(session_id, code)`; FK sessions; uuid refs: `product_id`; 1 `_minor` column | forced |
| `live.comments` | Every live comment, parsed and classified; unique external comment id (webhook dedupe); not published per item (D-063). | unique `(platform, external_comment_id)`; FK sessions; uuid refs: `product_id`, `contact_id` | forced |
| `live.sessions` | Live-selling sessions (scheduled, live, ended); `stats` frozen at the end; `rev` / `changed_at` trigger feeds the SSE stream. | unique `(platform, external_video_id)` where status <> 'ended'AND external_video_… | forced |
| `live.video_routes` | Platform video key to tenant / session routing for tenant-less Meta webhooks (cross-tenant by design). | — | enabled, no policy (SECURITY DEFINER only) |

```mermaid
flowchart LR
    live_claims["claims"]
    live_code_mappings["code_mappings"]
    live_comments["comments"]
    live_sessions["sessions"]
    live_video_routes["video_routes"]
    ext_crm_contacts(["crm.contacts"])
    ext_stock_products(["stock.products"])
    ext_stock_reservations(["stock.reservations"])
    ext_checkout_links(["checkout.links"])
    ext_sales_orders(["sales.orders"])
    live_claims --> live_comments
    live_claims --> live_sessions
    live_claims -.-> ext_crm_contacts
    live_claims -.-> ext_stock_products
    live_claims -.-> ext_stock_reservations
    live_claims -.-> ext_checkout_links
    live_claims -.-> ext_sales_orders
    live_code_mappings --> live_sessions
    live_code_mappings -.-> ext_stock_products
    live_comments --> live_sessions
    live_comments -.-> ext_stock_products
    live_comments -.-> ext_crm_contacts
```

*Solid arrows are intra-schema foreign keys; dashed arrows are cross-module references by uuid with no foreign key (D-048); rounded boxes are other modules' tables.*

### 4.10 pulse

**pulse** — ads, attribution and order-level profit. Migrations: `0001_schema`, `0002_core`, `0003_cancelled_index`, `0004_online_payments` (`pulse.order_costs.online jsonb`: per payments attempt `{provider, captured_minor, refunded_minor, lost_minor, fee_minor}`, so the provider's real fee replaces the `gateway_fee_bps` estimate), `0005_workspace_days` (`pulse.day_zones`, BUG-1043), `0006_meta_secret_env_only`, `0007_branch` (2026-12-23, B1: `order_economics.branch_id`, backfilled to the workspace's default branch; the daily KPI cache keeps no branch dimension, a branch's overview is aggregated from the orders on read). `*_on` columns are calendar days of the workspace's zone (`tenant.timezone`; Asia/Dhaka in Bangladesh), and `pulse.day_zones` says which zone a workspace's stored days are in. Module doc: [`modules/pulse.md`](modules/pulse.md).

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `pulse.ad_accounts` | Connected Meta ad accounts and `synced_through`. | unique `external_id` | forced |
| `pulse.ad_spend_daily` | Spend per ad per day (the ad account's days as Meta reports them), in account currency and reporting currency. | unique `(ad_id, date)`; FK ad_accounts, ads, campaigns; 2 `_minor` columns | forced |
| `pulse.ads` | Meta ads, with the boosted post id. | unique `external_id`; FK adsets, campaigns | forced |
| `pulse.adsets` | Meta ad sets. | unique `external_id`; FK campaigns | forced |
| `pulse.alerts` | Raised alerts (ROAS below threshold, spend spike, negative profit). | FK campaigns | forced |
| `pulse.attributions` | At most one per order: model (ref code, last touch, first touch), ad / campaign, allocation day, weight. | unique `order_id`; FK ads, campaigns; uuid refs: `order_id`, `conversation_id`, `contact_id` | forced |
| `pulse.campaigns` | Meta campaigns (external ids, names, status). | unique `external_id`; FK ad_accounts | forced |
| `pulse.carts` | Checkout links issued, opened and completed (funnel middle). | unique `jti`; uuid refs: `conversation_id`, `contact_id`, `order_id`; 1 `_minor` column | forced |
| `pulse.conversations` | Every non-sandbox conversation closer started (funnel top). | unique `conversation_id`; uuid refs: `conversation_id`, `contact_id` | forced |
| `pulse.daily_kpis` | Pre-aggregated KPIs per day of the workspace's zone; rebuildable. | unique `date`; 9 `_minor` columns | forced |
| `pulse.day_zones` | The IANA zone the workspace's stored days are counted in; `pulse.rezone` moves them to `tenant.timezone`. | primary key `tenant_id` | forced |
| `pulse.kpi_dirty` | Days awaiting KPI recomputation. | — | forced |
| `pulse.order_costs` | Shield cost facts per order (courier fees, return fee, COD fee, advance payments and refunds) plus the online payments' fees (`online`), kept apart so events commute. | unique `order_id`; uuid refs: `order_id`; 3 `_minor` columns | forced |
| `pulse.order_economics` | The order-level profit projection: inputs, timeline, derived economics, allocated ad cost, net profit; rebuildable. `branch_id` (B1) is the order's branch from its events. | unique `order_id`; uuid refs: `order_id`, `contact_id`, `conversation_id`, `branch_id`; 17 `_minor` columns | forced |
| `pulse.stock_moves` | Outgoing / return stock moves of orders (COGS inputs), unique per operation. | unique `operation_id`; uuid refs: `operation_id`, `order_id`; 1 `_minor` column | forced |
| `pulse.sync_runs` | One row per Meta sync attempt (ok / failed, rows, spend, error). | FK ad_accounts; 1 `_minor` column | forced |
| `pulse.touches` | Ad touches that can earn orders. | unique `(conversation_id, ad_ref, campaign_ref)`; uuid refs: `conversation_id`, `contact_id` | forced |

```mermaid
flowchart LR
    pulse_ad_accounts["ad_accounts"]
    pulse_ad_spend_daily["ad_spend_daily"]
    pulse_ads["ads"]
    pulse_adsets["adsets"]
    pulse_alerts["alerts"]
    pulse_attributions["attributions"]
    pulse_campaigns["campaigns"]
    pulse_carts["carts"]
    pulse_conversations["conversations"]
    pulse_daily_kpis["daily_kpis"]
    pulse_kpi_dirty["kpi_dirty"]
    pulse_order_costs["order_costs"]
    pulse_order_economics["order_economics"]
    pulse_stock_moves["stock_moves"]
    pulse_sync_runs["sync_runs"]
    pulse_touches["touches"]
    ext_sales_orders(["sales.orders"])
    ext_closer_conversations(["closer.conversations"])
    ext_crm_contacts(["crm.contacts"])
    ext_stock_operations(["stock.operations"])
    pulse_ad_spend_daily --> pulse_ad_accounts
    pulse_ad_spend_daily --> pulse_ads
    pulse_ad_spend_daily --> pulse_campaigns
    pulse_ads --> pulse_adsets
    pulse_ads --> pulse_campaigns
    pulse_adsets --> pulse_campaigns
    pulse_alerts --> pulse_campaigns
    pulse_attributions --> pulse_ads
    pulse_attributions --> pulse_campaigns
    pulse_attributions -.-> ext_sales_orders
    pulse_attributions -.-> ext_closer_conversations
    pulse_attributions -.-> ext_crm_contacts
    pulse_campaigns --> pulse_ad_accounts
    pulse_carts -.-> ext_closer_conversations
    pulse_carts -.-> ext_crm_contacts
    pulse_carts -.-> ext_sales_orders
    pulse_conversations -.-> ext_closer_conversations
    pulse_conversations -.-> ext_crm_contacts
    pulse_order_costs -.-> ext_sales_orders
    pulse_order_economics -.-> ext_sales_orders
    pulse_order_economics -.-> ext_crm_contacts
    pulse_order_economics -.-> ext_closer_conversations
    pulse_stock_moves -.-> ext_stock_operations
    pulse_stock_moves -.-> ext_sales_orders
    pulse_sync_runs --> pulse_ad_accounts
    pulse_touches -.-> ext_closer_conversations
    pulse_touches -.-> ext_crm_contacts
```

*Solid arrows are intra-schema foreign keys; dashed arrows are cross-module references by uuid with no foreign key (D-048); rounded boxes are other modules' tables.*

### 4.11 try

**try** — 3D / AR assets and share links. Migrations: `0001_schema`, `0002_core`. Module doc: [`modules/try.md`](modules/try.md).

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `try.assets` | 3D / 360 / overlay files per product (`glb`, `usdz`, `image360`, overlays) with status and metadata. | unique `(product_id, kind, md5(url))`; uuid refs: `product_id` | forced |
| `try.sessions` | One row per visit: duration, AR launches, rotations, CTA clicks, conversion (no FK to links by design). | uuid refs: `product_id` | forced |
| `try.share_links` | Signed share links (token hash only), expiry, revocation, views. | unique `token_hash`; uuid refs: `product_id`, `contact_id` | forced |

```mermaid
flowchart LR
    try_assets["assets"]
    try_sessions["sessions"]
    try_share_links["share_links"]
    ext_stock_products(["stock.products"])
    ext_crm_contacts(["crm.contacts"])
    try_assets -.-> ext_stock_products
    try_sessions -.-> ext_stock_products
    try_share_links -.-> ext_stock_products
    try_share_links -.-> ext_crm_contacts
```

*Solid arrows are intra-schema foreign keys; dashed arrows are cross-module references by uuid with no foreign key (D-048); rounded boxes are other modules' tables.*

### 4.12 play

**play** — gamified vouchers. Migrations: `0001_schema`, `0002_core` (applied on shared databases: further changes go in `0003_*`). Module doc: [`modules/play.md`](modules/play.md).

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `play.campaigns` | Spin / scratch campaign definition, window, budget counters and `version`. | 2 `_minor` columns | forced |
| `play.play_links` | Signed play links (token hash only), one per contact per campaign. | unique `token_hash`; FK campaigns; uuid refs: `contact_id` | forced |
| `play.plays` | One row per play with the audit JSON (candidates, weights, random draw). | FK campaigns, play_links, prizes, vouchers; uuid refs: `contact_id`; 1 `_minor` column | forced |
| `play.prizes` | Segments and outcomes with weight, stock and terms (at most 24 per campaign). | FK campaigns; uuid refs: `gift_product_id`; 3 `_minor` columns | forced |
| `play.vouchers` | Issued prizes: bearer code (unique per tenant), value or percent, expiry, redemption order. | unique `code`; FK campaigns, prizes; uuid refs: `contact_id`, `gift_product_id`, `order_id`; 3 `_minor` columns | forced |

```mermaid
flowchart LR
    play_campaigns["campaigns"]
    play_play_links["play_links"]
    play_plays["plays"]
    play_prizes["prizes"]
    play_vouchers["vouchers"]
    ext_crm_contacts(["crm.contacts"])
    ext_stock_products(["stock.products"])
    ext_sales_orders(["sales.orders"])
    play_play_links --> play_campaigns
    play_play_links -.-> ext_crm_contacts
    play_plays --> play_campaigns
    play_plays --> play_play_links
    play_plays --> play_prizes
    play_plays --> play_vouchers
    play_plays -.-> ext_crm_contacts
    play_prizes --> play_campaigns
    play_prizes -.-> ext_stock_products
    play_vouchers --> play_campaigns
    play_vouchers --> play_prizes
    play_vouchers -.-> ext_crm_contacts
    play_vouchers -.-> ext_stock_products
    play_vouchers -.-> ext_sales_orders
```

*Solid arrows are intra-schema foreign keys; dashed arrows are cross-module references by uuid with no foreign key (D-048); rounded boxes are other modules' tables.*

### 4.13 ops

**ops** — the control plane has no business tables of its own: it reads and writes `platform.*` through platform APIs. The one schema table annotates incidents. Migrations: `0001_schema`, `0002_incident_meta`, `0003_incident_meta_rls`, `0004_audit_retention_floor` (2026-12-12, BUG-0132: settings data only, no table; a stored `audit_retention_days` below 2555 is raised to 2555 and the old value kept in the audit log, function `ops.raise_audit_retention_floor()`), `0005_incident_source_module` (2026-12-25, beta C7: `incident_meta.source` gains `module`, an incident a module opened through `contracts.Incidents`, the autopilot's anomaly stop), `0006_incident_source_key` (2026-12-25, C7 review: `incident_meta.source_key`, the module and the caller's key, unique where set, so a retried job opens no second incident), `0007_training_exports` (2026-12-25, beta D5: the ledger of training-data exports). Module doc: [`modules/ops.md`](modules/ops.md).

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `ops.incident_meta` | Annotates `platform.incidents`: draft flag, source (manual / kill switch / seed / module: a module opened it through the `Incidents` port, 0005), the module's caller key `source_key` (unique where set, 0006), linked kill switch. | — | forced, platform-only policy |
| `ops.training_exports` | **Beta D5 (0007).** One row per de-identified training export an operator made: actor, reason, period, record count, the data's SHA-256, the manifest (counts per kind, versions, the pepper's fingerprint) and `tenant_ids`, the workspaces whose records it held (so an opt-out or erasure can be honoured later). `outcome` (`running` while it reads, then `exported`, `too_large` or `failed`; only an exported row has a SHA-256, CHECK). The data itself is never stored; the rate limit (three in 24 hours) counts these rows, one per attempt, so refused attempts count too. | — (`tenant_ids` uuid[], no FK; GIN index) | forced, platform-only policy |

```mermaid
flowchart LR
    ops_incident_meta["incident_meta"]
    ops_training_exports["training_exports"]
```

*Solid arrows are intra-schema foreign keys; dashed arrows are cross-module references by uuid with no foreign key (D-048); rounded boxes are other modules' tables.*

### 4.14 payments

**payments** — Flow B of [ADR-0021](../adr/0021-payment-providers.md): a shopper pays the merchant straight into the merchant's own account (bKash or Nagad merchant account in Bangladesh, Stripe Connect elsewhere). Migrations: `0001_schema` (schema), `0002_core` (the seven tables, forced RLS, the four `SECURITY DEFINER` functions of §1), `0003_nagad` (2026-12-02: `provider_accounts.provider` may be `nagad`), `0004_nagad_first_class` (refund `origin` may be `manual`; function `payments.backfill_nagad_enabled()`), `0005_sslcommerz` (2026-12-03, [ADR-0021 v0.4 note](../adr/0021-payment-providers.md): the `provider_accounts.provider` CHECK also allows `sslcommerz`; **no new table**, no new policy: attempts, refunds and webhook events already carry the provider name as text). Every amount is `*_minor bigint` + `currency`; there is **no payer name, phone, e-mail or card data** in any column (payer details go to the provider only; card numbers are redacted from free text). DB checks hold the money invariants: `captured_minor <= amount_minor` and `refunded_minor + dispute_lost_minor <= captured_minor`; at most one `pending` refund per attempt. `tenant_id` references `platform.tenants` since `0007_tenant_fk` (2026-12-12, BUG-0475; §3.1). `0008_provider_overrides` (2026-12-18, BUG-0481, [ADR-0021 §3 note](../adr/0021-payment-providers.md)) adds the eighth table, an operator's per-workspace override of the country pack's providers. `0010_amount_mismatch_review` (2026-12-19, BUG-1006) only replaces two `SECURITY DEFINER` functions: `due_tenants` skips open attempts held for review (`failure_code amount_mismatch`) and `health_counts` reports them as `review_attempts`. `0011_bkash_api_and_ipn` (2026-12-19, BUG-0501, [ADR-0021 note](../adr/0021-payment-providers.md)) adds `attempts.provider_api` (the provider API an attempt was made on, so it is always operated through it) and the ninth table, the bKash IPN's subscription confirmations. Module doc: [`modules/payments.md`](modules/payments.md).

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `payments.attempts` | One try at collecting money for a `(purpose, ref_type, ref_id)` (`order_prepayment` or `advance_fee`; the reference is usually `sales.order`): provider ids, status machine (created, requires_action, authorised, captured, partially_refunded, refunded, disputed, failed, expired, voided, cancelled), amounts (captured, refunded, dispute-lost), provider fee, application fee, net, FX `settlement` json, next action, payment-method display data (brand, last four, expiry only), idempotency key and request hash, `late_capture`, `version`, `provider_api` (2026-12-19, BUG-0501: the provider API the attempt was made on, bKash `v1.2.0-beta` or `v2`; NULL = the provider's only or default API, i.e. every attempt made before). | unique `idempotency_key`; unique `(purpose, ref_type, ref_id, number)`; **global** unique `(provider, provider_ref)`; `ref_id` is a polymorphic uuid reference; 7 `_minor` columns | forced |
| `payments.disputes` | Chargebacks: provider dispute id, status (open, won, lost, closed), provider status, reason, amount. | unique `(provider, provider_dispute_id)`; FK attempts; 1 `_minor` column | forced |
| `payments.ipn_subscriptions` | The bKash Instant Payment Notification's AWS SNS subscription confirmations of the workspace's listener (2026-12-19, BUG-0501): provider (`bkash`), topic ARN, SNS confirmation URL, SNS message id, SNS timestamp (`sent_at`), status (pending, confirmed, failed), error, `confirmed_at`. A confirmation whose SNS signature checked out but whose topic the workspace has not saved is held here (pending) and confirmed when the merchant saves that topic, within two days of `sent_at`. Nothing in a row is trusted: it only remembers a signed SNS confirmation URL for its topic. | unique `(tenant_id, provider, topic_arn)`; FK `platform.tenants`; at most 5 unconfirmed rows per workspace (the service deletes the oldest) | forced |
| `payments.provider_accounts` | The merchant's account per rail (`provider` in `bkash`, `stripe`, `nagad`, `sslcommerz`, `simulator`): mode (simulator, test, live), status (pending, active, restricted, disabled), Stripe connected account id (`acct_…`, not a secret), charges / payouts / details flags, capabilities and requirements from Stripe. A Stripe row is mirrored from the merchant's **own full Stripe account** only: any other configuration is stored `restricted` with `last_error = account_not_merchant_owned` (D-587). The merchant's SSLCommerz credentials (`store_id`, masked `store_passwd`) are tenant **settings**, not columns here; since 2026-12-04 every provider secret in those settings (bKash, Nagad, SSLCommerz, the platform Stripe keys) is stored **sealed** by `platform/vault` (`payments:<setting path>`, bound to the workspace or, for the global layer, `uuid.Nil`). | unique `provider`; **global** unique `(provider, external_account_id)` | forced |
| `payments.provider_overrides` | An operator's override of one workspace's payment providers (2026-12-18, BUG-0481): the providers it keeps (`text[]`, possibly empty: cash on delivery only), the reason (3–500 characters; the merchant reads it), `set_by` (the operator; ops only), `created_at` (first set since the last clear), `updated_at` (its last change, shown as "set at"), `version` (optimistic lock: a change or a clear applies only to the version it read). It only ever **narrows** the country pack (never Stripe or cards for a Bangladeshi workspace outside the card contingency, never bKash elsewhere, never Nagad for shoppers). None by default; clearing deletes the row and the audit log keeps the history (`payments.provider_override.set` / `.cleared`). | unique `tenant_id` (one row per workspace); FK `platform.tenants` | forced |
| `payments.refunds` | Refunds per attempt: `seq` (idempotency op `refund-<seq>`), provider refund id, status, `origin` (`owletly`, `provider` = made in the provider's dashboard, or `manual` = a refund the merchant makes in a panel of a provider without a refund API, Nagad, and confirms in Owletly with its reference), reason, `sending_since` (the claim of a provider call under way or ended without its answer recorded: one call per refund at a time, BUG-1002); one `pending` refund per attempt. | unique `(attempt_id, seq)`; unique `attempt_id` where status = 'pending'; FK attempts; 1 `_minor` column | forced |
| `payments.settlement_lines` | Balance lines of a payout (charge, refund, dispute, fee, adjustment) linked to attempts. | unique `(settlement_id, line_no)`; FK settlements; uuid refs: `attempt_id` (intra-schema, no FK); 3 `_minor` columns | forced |
| `payments.settlements` | Provider payouts with gross, fees, net and arrival date; published as `payments.settlement.recorded` once paid. | unique `(provider, provider_settlement_id)`; 3 `_minor` columns | forced |
| `payments.webhook_events` | Every provider event received: type, `verified`, connected account, object ref, attempt, SHA-256 digest of the body (no raw payload), status (received, processed, ignored, failed), error, process count. | **global** unique `(provider, event_id)` (the dedupe) | forced |

```mermaid
flowchart LR
    payments_attempts["attempts"]
    payments_disputes["disputes"]
    payments_ipn_subscriptions["ipn_subscriptions"]
    payments_provider_accounts["provider_accounts"]
    payments_provider_overrides["provider_overrides"]
    payments_refunds["refunds"]
    payments_settlement_lines["settlement_lines"]
    payments_settlements["settlements"]
    payments_webhook_events["webhook_events"]
    ext_ref_entities(["sales.orders and other ref_type entities"])
    payments_attempts -.-> ext_ref_entities
    payments_disputes --> payments_attempts
    payments_refunds --> payments_attempts
    payments_settlement_lines --> payments_settlements
```

*Solid arrows are intra-schema foreign keys; dashed arrows are cross-module references by uuid with no foreign key (D-048); rounded boxes are other modules' tables.*

**SSLCommerz in these tables (2026-12-03, dormant).** An attempt's `provider` is `sslcommerz` and its `provider_ref` is the `tran_id` (`S` plus 26 characters of Crockford base32 of the attempt id, 27 in all, D-600), unique per attempt under the existing **global** `(provider, provider_ref)` key; SSLCommerz's IPN (`/hooks/payments/sslcommerz`) is routed to the workspace by that key through the existing `payments.route_attempt` function by that reference.
The SSLCommerz session key is kept only in the attempt's provider metadata; a pending refund keeps SSLCommerz's refund reference in `refunds.provider_refund_id` (a refund accepted without one becomes a `manual` refund, audit `payments.refund.manual_required`). No card data and no shopper address is stored in any column.

### 4.15 billing

**billing** — Flow A of [ADR-0021](../adr/0021-payment-providers.md): a merchant pays Owletly for its subscription. Migrations: `0001_schema` (schema), `0002_init` (six tables), `0003_tax_revenue` (2026-12-02, [ADR-0022](../adr/0022-tax-per-market-country-locked.md): the tax snapshot on invoices, `credit_notes`, `tax_profiles`, `fx_rates`, `provider_tax_rates`), `0004_card_contingency` (2026-12-03: `subscriptions.contingency`, the Bangladesh card contingency of [ADR-0021's v0.4 note](../adr/0021-payment-providers.md); no new table) and `0005_payment_action_required` (2026-12-03, BUG-0567: `invoices.action_required_at`, `invoices.action_url`, a new `dunning_events.kind`; no new table). Money is `amount_minor` + `currency`. Subscription transitions commit together with `platform.tenants` (plan label, `status`) inside one platform transaction, so a suspension for non-payment goes through the existing `tenant_suspended` path. `tenant_id` references `platform.tenants` since `0074_tenant_fk` (2026-12-12, BUG-0475; §3.1; the platform-wide tables without `tenant_id` are unchanged). Module doc: [`modules/billing.md`](modules/billing.md).

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `billing.dunning_events` | What the dunning sweep did (`kind`: reminder, past_due, grace, suspended, suspension_skipped, reactivated, payment_failed, trial_ending, trial_ended, and since 0005 `action_required` = a card renewal that waits for the owner's 3-D Secure confirmation); the unique `dedupe_key` makes every step happen once. | unique `dedupe_key`; FK invoices, subscriptions | forced |
| `billing.invoice_sequences` | Per-rail, per-year invoice counters (new invoices `OWL-BD-2026-000001` since the v0.5 rebrand, D-666; the `OWL-BD-2026-…` series already issued is untouched and keeps its own counter); platform-level, incremented with `UPDATE … RETURNING` inside the invoice's own transaction so numbers are gapless. Holds no tenant data. | PK `(prefix, year)` | **none** (no `tenant_id`) |
| `billing.invoices` | Platform invoices (Owletly to the merchant): gapless number per rail and year (Bangladeshi invoices per fiscal year, July–June), kind (subscribe, renewal, provider), lines, amount (the total), status (open, paid, void), legal issuer snapshot, `provider` = the **settlement account** that collected it (bkash, nagad, stripe), provider invoice id, current payment attempt and hosted-page URL. **Tax (0003):** `net_minor` (NULL = a legacy invoice: net equals the total) + `tax_minor` = `amount_minor` (CHECK), `tax_status` (`legacy`, `computed`, `not_registered`, `unconfigured`, `provider`), `tax_regime`, `tax_country`, `customer_country`, `tax_code`, `tax_rate_bps`, `tax_inclusive`, the frozen `tax` snapshot (regime, version, rule, issuer and buyer details, required fields, source, `verified_by_adviser`, warnings) and the VAT-withheld-at-source fields `vds_withheld_minor` (≤ tax), `vds_status` (`none`, `pending`, `received`), `vds_certificate`, `vds_certificate_date` (a received status needs both). **Waiting for the customer (0005):** `action_required_at` (NULL = not waiting; set when Stripe says a card renewal needs the owner's 3-D Secure confirmation) and `action_url` (Stripe's hosted invoice page the owner confirms on; CHECK absolute `http(s)`, at most 2000 characters; pulled from the provider before it is stored, never card data), both cleared when the invoice is paid or voided. | **global** unique `number`; **global** unique `(provider, provider_invoice_id)`; FK subscriptions; 4 `_minor` columns; indexes on `(rail, issued_at)` and `(rail, paid_at)` for the platform-wide revenue and tax reports | forced |
| `billing.credit_notes` | Refunds recorded against paid invoices (the refund itself is made on the provider): gapless number (`OWL-BD-CN-2026-000001` for new credit notes; earlier ones are `OWL-BD-CN-…`), rail, currency, `amount_minor` = `net_minor` + `tax_minor` (CHECK), reason, reference (unique per invoice), `refunded_at`, the original invoice's regime, code, rate and the tax effect (`tax` jsonb; Mushak-6.7 fields for Bangladesh), `created_by`. | **global** unique `number`; unique `(tenant_id, invoice_id, reference)`; FK invoices; 3 `_minor` columns | forced |
| `billing.fx_rates` | The platform FX table for the revenue report's converted total: `from_currency`, `to_currency`, `rate numeric(18,8)`, `as_of`, `source`, note, `created_by`. Platform-level: **no `tenant_id`, no tenant data**; written by the audited action `billing.set_fx_rate`. | unique `(from_currency, to_currency, as_of)` | **none** |
| `billing.notifications` | Owner notices for the console (recipients are owner user ids; there is no e-mail infrastructure yet); unique `dedupe_key`. | unique `dedupe_key`; FK invoices; uuid refs: `recipients` (identity user ids, array) | forced |
| `billing.provider_tax_rates` | The provider-side tax-rate ids billing created on the team's Stripe account (`txr_…`), one per (regime, code, rate, inclusive) key and mode, so a rate is created once and reused. Platform-level: no tenant data. | PK `(provider, mode, key)` | **none** |
| `billing.subscriptions` | The one current subscription per workspace: plan, pending plan, rail (bkash / stripe), collection (`owletly_managed` / `provider_managed`), status machine (trialing, active, past_due, grace, suspended, cancelled), price snapshot, period, trial end, cancel flag, provider customer and subscription ids, dunning clocks (`past_due_since`, `grace_until`, `suspended_by_billing`), `version`; **`contingency` (0004)** = `'bd_card'` for a Bangladeshi workspace whose subscription moved to the card rail through the dormant Bangladesh card contingency (rail `stripe`, issuer and holder Lumetrix), NULL otherwise, with a partial index for ops' count. | unique `tenant_id` (one per workspace); **global** unique `(rail, provider_subscription_id)`; 1 `_minor` column | forced |
| `billing.tax_profiles` | The workspace's buyer details and declarations used as tax evidence on Owletly's invoices (one per tenant): legal name, address, tax id (BIN / ABN), `business_status` (unknown, business, consumer), `withholding_entity` (Bangladesh: deducts VAT at source), `australian_establishment` (a customer outside Australia that has one), `declared_at` and the operator's review (`operator_reviewed_at/by`, note). | unique `tenant_id` | forced |
| `billing.webhook_events` | Verified provider events already processed; the global unique `(provider, event_id)` refuses a replay or a copy delivered for another tenant. | **global** unique `(provider, event_id)` | forced |
| `billing.fx_proposals` | Month-end rates fetched from the Reserve Bank of Australia and Bangladesh Bank (0006, P2-08), waiting for a person to approve or reject them before they enter `fx_rates`; the published figures they came from. | unique `(month, from_currency, to_currency)` while proposed | **none** (platform-level) |
| `billing.invoice_documents` | The rendered Mushak-6.3 / tax-invoice PDF of an invoice per label language (0077, E13), kept as long as the invoice (a tax record); bytes in the database (no object store, ADR-0026), at most 2 MiB, with its SHA-256. | PK `(tenant_id, invoice_id, lang)`; FK invoices | forced |
| `billing.payment_refunds` | Money Owletly must give back (0006, BUG-0571): a duplicate subscription payment or a capture on a closed invoice, refunded to the paying wallet or card (status pending, refunded, manual_required for Nagad, credit_requested with the merchant's written request, failed). | unique `(tenant_id, provider, payment_ref)`; FK invoices; 1 `_minor` column | forced |
| `billing.revenue_months` | Months a person closed after the rates were approved (0006, P2-08): the reporting currency, the approved rates used and the totals per holder frozen at closing. Aggregates only. | PK `month` | **none** (platform-level) |
| `billing.subscription_items` | Per-module billing (0006, B-10, P2-05): one row per module a workspace pays for on the modular plan; status active, removing (until `remove_at`, the period end) or scheduled; the list price when added; source. | unique `(tenant_id, code)`; FK subscriptions; 1 `_minor` column | forced |
| `billing.token_buckets` | One grant of action tokens (0072, ADR-0027): source (free_start, grant, plan, pack), product, tier or pack, period, tokens granted and left, the value paid net of tax and the deferred revenue left, holder, account, expiry, the invoice of a pack, a grant's kind and reason, state (open, expired, refunded). | unique free start per product, plan per tier and period, pack per invoice, `dedupe_key`; FK invoices; 2 `_minor` columns | forced |
| `billing.token_grant_requests` | Operator grants above the second-approver threshold, waiting for a second operator (0072): tokens, kind, reason, who asked and decided, the bucket granted. | FK token_buckets | forced |
| `billing.token_ledger` | Append-only token ledger (0072; triggers refuse UPDATE and DELETE except the owner's marked purge): every grant, consumption, reservation, settlement, release, expiry, adjustment, refund, debt and shadow refusal, with the value recognised. Action codes, counts and opaque ids only (D-746). | unique `(tenant_id, kind, action, action_id, bucket)` (a retried action is never charged twice); FK token_buckets; 1 `_minor` column | forced |
| `billing.token_reservations` | Tokens held by an action whose size is known at its end (0072: calls, broadcasts, live sessions): units, tokens, mode (shadow, enforce), state (held, settled, released, expired), expiry. | unique `(tenant_id, action, action_id)` | forced |
| `billing.workspace_tiers` | The v2 product tiers a workspace holds (0072): one row per product (free, payg, plan, add_on), quantity (an add-on's: extra outlets), source (default, migration, operator, purchase, pilot, alpha), a plan's token period. | unique `(tenant_id, product)` | forced |

```mermaid
flowchart LR
    billing_credit_notes["credit_notes"]
    billing_dunning_events["dunning_events"]
    billing_fx_rates["fx_rates"]
    billing_invoice_sequences["invoice_sequences"]
    billing_invoices["invoices"]
    billing_notifications["notifications"]
    billing_provider_tax_rates["provider_tax_rates"]
    billing_subscriptions["subscriptions"]
    billing_tax_profiles["tax_profiles"]
    billing_webhook_events["webhook_events"]
    ext_identity_users(["identity.users"])
    billing_credit_notes --> billing_invoices
    billing_dunning_events --> billing_invoices
    billing_dunning_events --> billing_subscriptions
    billing_invoices --> billing_subscriptions
    billing_notifications --> billing_invoices
    billing_notifications -.-> ext_identity_users
```

*Solid arrows are intra-schema foreign keys; dashed arrows are cross-module references by uuid with no foreign key (D-048); rounded boxes are other modules' tables.*

### 4.16 edu

**edu** — owlEDU, the merchant academy (ADR-0023, D-663). Migrations: `0001_schema` (schema), `0002_academy` (eight tables, policies and indexes). Module doc: [`modules/edu.md`](modules/edu.md) (§4 explains the access pattern, §5 the API).

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `edu.courses` | **Global.** A course: slug, product tag (`owletly`, `erp`, `keeper`, `live`, `edu`, `xr` or `payments`), difficulty, title and summary in English and Bangla, position, status (`draft` or `published`), source (`starter` or `authored`), `published_at`. | PK `id`; unique `slug`; uuid refs: `updated_by` (the platform administrator) | forced; `read_published` (SELECT), `platform_all` |
| `edu.lessons` | **Global.** A lesson: slug, position, product tag, `contexts[]` (screen ids where it is a tip), bilingual title, summary and markdown body, estimated minutes, optional `quiz` (jsonb: questions, **answer keys** and explanations, never sent to a workspace), status, source. | FK `courses` (cascade); unique `slug` | forced; `read_published` (a lesson only while its course is published), `platform_all` |
| `edu.content_state` | **Global.** One row: the installed starter-academy version, so a newer binary adds only what is missing. | PK `id` | forced; `platform_all` only |
| `edu.progress` | One row per person and lesson: `started` or `completed`, quiz attempt count, best score, passed. Completion is idempotent. | unique `(tenant_id, user_id, lesson_id)`; FK `lessons` (cascade); uuid refs: `user_id`, `course_id` (a copy of the lesson's course) | forced (`tenant_isolation`) |
| `edu.quiz_attempts` | Every graded attempt: the answers given, correct and total counts, score and pass. | FK `lessons` (cascade); uuid refs: `user_id` | forced |
| `edu.course_completions` | Recorded once per person and course, when every published lesson is complete; later lessons do not undo it. | PK `(tenant_id, user_id, course_id)`; FK `courses` (cascade) | forced |
| `edu.activity_days` | One row per person and local day with the number of lessons touched; the source of the learning streak. | PK `(tenant_id, user_id, day)` | forced |
| `edu.tip_dismissals` | Lessons a person hid from the contextual tips. | PK `(tenant_id, user_id, lesson_id)`; FK `lessons` (cascade) | forced |

```mermaid
flowchart LR
    edu_courses["courses (global)"]
    edu_lessons["lessons (global)"]
    edu_content_state["content_state (global)"]
    edu_progress["progress"]
    edu_quiz_attempts["quiz_attempts"]
    edu_course_completions["course_completions"]
    edu_activity_days["activity_days"]
    edu_tip_dismissals["tip_dismissals"]
    ext_identity_users(["identity.users"])
    edu_lessons --> edu_courses
    edu_progress --> edu_lessons
    edu_quiz_attempts --> edu_lessons
    edu_course_completions --> edu_courses
    edu_tip_dismissals --> edu_lessons
    edu_progress -.-> ext_identity_users
    edu_quiz_attempts -.-> ext_identity_users
    edu_course_completions -.-> ext_identity_users
    edu_activity_days -.-> ext_identity_users
    edu_tip_dismissals -.-> ext_identity_users
```

*Solid arrows are intra-schema foreign keys (progress rows reference global lessons: foreign-key checks bypass RLS, so a workspace can record progress only on a lesson it can read); dashed arrows are cross-module references by uuid with no foreign key (D-048); rounded boxes are other modules' tables. Deleting a lesson or course that has progress is refused by the module (`409 has_progress`), not by the database.*

### 4.17 connect

**connect** — Owletly connect, Apps & channels ([ADR-0025](../adr/0025-owletly-connect-commerce-platforms.md), D-739..D-746). Migrations:
`0001_init` (eleven tables, forced RLS, the four `SECURITY DEFINER` functions `route_account`, `route_state`,
`due_connections`, `health_rows`: ids and counters only) and `0004_settlement_privacy_sourcing` (2026-12-04, run 2:
status-aware payouts and `payout_lines`, order fees / tax / settlement / channel shipment on `order_links`,
`channel_held` and `issues` on `listing_links`, the `push_failed` alert source, webhook registration state and
`credential_kind` on `connections`, app-credential extras, `channel_listings`, `privacy_requests`, `sourcing_orders`),
`0002_open_platform` (outbound webhook endpoints and deliveries, AI listing drafts, three delivery / rewrap sweep
functions), `0005_channel_refunds` (`order_links.settlement` may be `refunded`), `0006_mcp_usage`, `0007_landing_links`
(+ `route_landing`, `landing_due`), `0008_listing_jobs` and **`0009_reconnect_review_dismiss`** (2026-12-05, run 4:
`oauth_states.reconnect_connection_id`, `connections.reconnected_at`, the Meta catalog privacy review
`connections.meta_user_hash` / `review_reason` / `review_ref` / `review_at`, dismissed imports
`order_links.dismissed_by` / `dismissed_reason` / `dismissed_at`, `app_credentials.secret_envs`, and the functions
`flag_meta_user` and `review_rows`), the 2026-12-05 reviews' `0010_run5_hardening`, `0011_channel_reductions` and `0012_reliability_policies`, and **`0016_alpha_phase2`** (2026-12-07, alpha Phase 2: the six tables below, review deadline and account-move columns on `connections`, the WooCommerce shop code on `oauth_states`, `channel_qty` on `listing_links`, `supplier` / `auto` on `sourcing_orders`, dismissal requests and settlement `gateway` on `order_links`, `review_rows` with the deadline, `assist_rows`; [connect.md](modules/connect.md) §15), **`0013_erasure_cancel`** (2026-12-05 minor fixes: `privacy_requests.status` may be `cancelled`, `privacy_requests.cancelled_at`), and **`0014_order_link_remitted_tax`** (2026-12-05 last leftovers: `order_links.channel_remitted_tax_minor`). `0003_*` (Meta connect) stays unused (closer holds Meta connect, D-789). Money is `*_minor bigint` +
`currency`; quantities `numeric(18,4)`. **No token, secret or buyer contact detail is stored in clear**: credentials are
sealed by `platform/vault` (purpose `connect:<connection>:<field>`, bound to the tenant); privacy requests hold the
platform's customer and order ids only; webhook bodies are kept until processed. Module doc: [`modules/connect.md`](modules/connect.md) §4.

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `connect.app_credentials` | **Global.** The operator's public extras of Owletly's app at each platform (`connect.set_app_extras`): API version override and public `extra` (Meta `config_id` / `whatsapp_config_id`, Amazon `pii_role` / `version` / `lwa_token_url`), `updated_by` / `updated_at`. **Nothing of the app itself** (D-1676, CRED-2 2026-12-22): the client id and the secrets live in the server's `.env` (`OWLETLY_<PLATFORM>_*`, read once into the integrations hub); migration `0053_app_credentials_env_only` cleared and dropped `client_id`, `sealed_client_secret`, `sealed_webhook_secret`, `client_secret_hint`, `sealed_extra` (run 2) and `secret_envs` (run 4). | PK `platform` | none (no tenant data; platform transactions only) |
| `connect.connections` | Tenant ↔ platform account: mode, status, capabilities, settings (incl. `platform` settings), clearing account code, health counters, poll times, ops kill switch, `credential_kind` (oauth \| api_key), `webhooks_url` / `webhooks_at` / `webhooks_error`. **Run 4:** `reconnected_at` (in-place reconnect); `meta_user_hash` (meta_catalog only: closer's HMAC of the Facebook user who granted it, never the id; cleared on disconnect) and the privacy review `review_reason` (`meta_data_deletion`), `review_ref` (the request's confirmation code), `review_at`. | global unique `(platform, external_account_id)` while not disconnected; partial indexes on `meta_user_hash` and on flagged rows | forced |
| `connect.credentials` | Sealed access / refresh tokens and extras; token hint, vault key id, scopes, expiry. Deleted on disconnect / uninstall. | unique `(tenant_id, connection_id)`; FK `connections` | forced |
| `connect.oauth_states` | Pending consent: SHA-256 of the state, sealed PKCE verifier, redirect URI, return URL, initial settings; single use, 15 minutes; `reconnect_connection_id` (run 4) = the connection an in-place reconnect renews. **0010 (run 5) consent binding:** `bind_hash` (digest of the starting browser's cookie nonce), `sealed_pending` (a grant waiting for that browser or the starter's confirmation, vault-sealed, dropped after 15 minutes), `pending_at`, `pending_account`, `confirm_hash` (digest of the one-time confirmation token). | unique `state_hash`; uuid refs: `connection_id`, `reconnect_connection_id` | forced |
| `connect.listing_links` | Channel variant ↔ Owletly product: buffer, cap, pause, dirty flag, last push, failures, `channel_held` (stock the channel holds, never pushed), `issues` (the channel's review findings). | unique `(tenant_id, connection_id, external_variant_id)`; FK `connections`; uuid refs: `product_id` (stock) | forced |
| `connect.sync_cursors` | Opaque cursor per stream (orders, payouts, catalog). | unique `(tenant_id, connection_id, stream)` | forced |
| `connect.order_links` | Channel order ↔ sales order: state (imported, failed, skipped with `skip_reason` history_closed \| history_too_old \| **dismissed**), payment, `payment_method`, `tax_minor`, `fee_minor` / `fee_entry_id`, `collected_at`, settlement (`settled_payout_id`, `settled_at`, `settlement` payout \| manual \| refunded), the channel's shipment (`channel_carrier`, `channel_tracking`, `channel_label_ref`, `rts_at`); run 4: `dismissed_by`, `dismissed_reason`, `dismissed_at` (a failed import given up on, audited); 2026-12-05 (migration 0011): `reduced_minor` — what the channel took off the order after import (cancelled items, partial refunds) that connect applied; the channel still owes `total_minor − fee_minor − reduced_minor`. 0010 / 0012 (2026-12-05 reviews): `fulfillment_due_at` / `fulfillment_retry_at` / `fulfillment_error` (a shipment owed to the channel, caught up by the tick), `closed_at` (the channel order reached a final status; backfilled) and `pii_redacted_at` (the marketplace buyer-data retention removed the buyer's data), `rts_requested_at` / `rts_error` (a ready-to-ship request queued for the channel), `payment_ref`, `refund_recorded_at`, `status_sync_error` / `status_sync_failed_at`; 0014 (2026-12-05): `channel_remitted_tax_minor` — tax the channel collects and remits itself (Amazon marketplace facilitator), in the link's `currency`, outside `total_minor` and `tax_minor` (filled at import; 0 otherwise). | unique `(tenant_id, connection_id, external_order_id)`; uuid refs: `order_id` (sales), `fee_entry_id` (books) | forced |
| `connect.webhook_inbox` | Verified webhooks, idempotent per platform event id; raw body until processed. | unique `(tenant_id, connection_id, event_id)` | forced |
| `connect.sync_runs` | One row per sync run (kind, trigger, status, counts, error, detail). Since run 4 a failed or partial run always carries error text ("n of m items failed: <code> <message> (<ref>)") and `detail.item_errors` (the first five failed items: ref, code, message — ids and error text only). | FK `connections` | forced |
| `connect.oversell_alerts` | Owner alerts: oversell at import (product paused everywhere), repeated (`push`) or permanent (`push_failed`, run 2) push failures of one listing (`link_id`). | uuid refs: `product_id`, `order_id`, `link_id` | forced |
| `connect.payouts` | A channel payout, upserted by external id (status and amounts follow the channel); posting status (pending, posted, failed, reversed), `posting_version`, `posted_fingerprint`, `reversal_entry_ids[]`, `prebooked_fees_minor`. | unique `(tenant_id, connection_id, external_payout_id)`; CHECK net = gross − fees − shipping − refunds + adjustments; uuid refs: `journal_entry_id` (books) | forced |
| `connect.payout_lines` | **Run 2.** A payout's settlement lines (sale, refund, fee, shipping, adjustment; signed), matched to orders by external order id. | unique `(tenant_id, payout_id, line_no)`; FK `payouts` (cascade) | forced |
| `connect.channel_listings` | **Run 2.** Per-channel listing data of a product on a connection: category, attributes, per-variant SKU attributes. | unique `(tenant_id, connection_id, product_id)`; uuid refs: `product_id` (stock template / standalone product) | forced |
| `connect.privacy_requests` | **Run 2.** A privacy request (customer redact, shop redact, data request, disconnect erasure): platform request id, platform customer id, external order ids, status, counts, due date, export / completion. **0013 (2026-12-05):** status `cancelled` + `cancelled_at` — a disconnect erasure that had not run when the owner connected the same account again (nothing erased; the reason in `error`). | unique `(tenant_id, inbox_id)`; FK `connections` | forced |
| `connect.sourcing_orders` | **Run 2.** A supplier (dropship) order per offer of an Owletly order: status (draft → confirmed → placed → paid / shipped / delivered; cancelled, failed), external order id, supplier total, carrier, tracking, who confirmed. 0012: `place_retry_at` (a confirmed order not placed yet is placed again by the tick from then; NULL = nothing to retry). | unique active `(tenant_id, order_id, offer_id, variant_id)`; uuid refs: `order_id` (sales), `product_id` (stock) | forced |
| `connect.webhook_endpoints` | **Open platform (0002).** A workspace's outbound webhook endpoint: URL, subscribed event types, sealed signing secret (+ the previous one for 24 h after a rotation), status (active, disabled, auto-disabled with a notice), failure counters. | gin index on `event_types` of active endpoints | forced |
| `connect.webhook_deliveries` | **Open platform (0002).** One delivery attempt chain of an event to an endpoint: payload (the allow-listed fields), status, attempts, next attempt, response code, replay link. | FK `webhook_endpoints` (cascade); self-FK `replay_of`; unique `(endpoint_id, event_id)` for event deliveries | forced |
| `connect.listing_drafts` | **Open platform (0002).** AI listing writer drafts per (connection, product, language): title, bullets, description, category hint, `attributes` (editable since run 4; on publish they fill only what the owner's channel details leave empty), warnings, provider / model, status (draft → approved → published; rejected, superseded). Training `provenance` (`contracts.ListingDraftProvenance`: the platform the product's facts were imported from, `model:<writer>`, or `owletly`; `model:api` once an API key or OAuth client edited a first-party draft; historic drafts backfilled to a platform, `model:<writer>` or `unknown`, never `owletly`) and `training_consent` (0054, beta D5). | FK `connections`; one approved / published draft per `(connection_id, product_id)`; uuid refs: `product_id` (stock) | forced |
| `connect.mcp_usage` | **Follow-up (0006).** MCP usage per workspace, API key and hour: requests, tool calls, errors, refusals, rate-limited — counters only, never a tool's inputs or outputs. | index on `hour` | forced |
| `connect.landing_links` | **Follow-up (0007).** The stable catalog landing link per (connection, product): public 22-character slug, the published listing, the accepted link, visit counter. | unique `slug`; unique `(tenant_id, connection_id, product_id)`; FK `connections`; uuid refs: `product_id` | forced |
| `connect.listing_jobs` | **Follow-up (0008).** An AI listing-writer job over several products / connections: progress (`done` / `total`), failed count, per-product errors, status; resumable after a worker crash. | uuid refs: the platform job | forced |
| `connect.last_unit_decisions` | **Alpha Phase 2 (0016, P2g).** Two channels sold the last unit: product, winner and loser orders (loser link, connection, platform, external id), rule (arrival · channel_time · channel_order), action (auto_cancel · owner_approval), status, cancel on channel (done · by_hand · failed; `failed` = nothing was cancelled, not even in Owletly: the owner cancels and refunds on the channel), owner's decision and note. The API adds both orders' channel numbers from `order_links`. | unique `(tenant_id, loser_order_id)`; FKs `loser_link_id`, `loser_connection_id`; uuid refs: `product_id`, `winner_order_id`, `loser_order_id` | forced |
| `connect.product_safety_buffers` | **0016, P2g.** Units of a product withheld from slower channels. | PK `(tenant_id, product_id)`; uuid ref `product_id` | forced |
| `connect.settlement_imports` | **0016, P2h.** One imported gateway settlement report (api · csv): totals, matched / queued orders, booked net, status (booked · partial · queued). | unique `(tenant_id, connection_id, external_id)` | forced |
| `connect.reconciliation_items` | **0016, P2h.** A settlement line Owletly could not book (reason, report amounts, expected amount), the person's decision (accepted · ignored · resolved by retry) and its journal entry. | FKs `connection_id`, `import_id`; uuid ref `journal_entry_id` | forced |
| `connect.assist_requests` | **0016, P2k.** A merchant's "assist me" request (platform, shop, message) and ops' handling (status, note). Ops lists them through `assist_rows` (ids, platform, status only). | FK `connection_id` (optional) | forced |
| `connect.channel_stock_corrections` | **0016, P2l.** The owner's hand corrections of a channel-held count (before, after, reason, actor). `listing_links.channel_qty` / `_at` / `_source` hold the count itself. | FK `link_id` | forced |
| `connect.mcp_confirmations` | AI-assistant orders above an amount that wait for a person (0041, NEW-18, D-1080): the key or OAuth grant, the tool, the draft order, total and threshold, status (pending, approved, rejected, expired, failed), who decided and why. | unique `(tenant_id, order_id)`; uuid refs: `api_key_id` (identity), `order_id` (sales) | forced |

SECURITY DEFINER functions (ids and counters only): `route_account`, `route_state`, `due_connections`, `health_rows`
(0001), `due_webhook_deliveries`, `webhook_delivery_tenants`, `webhook_secrets_to_rewrap` (0002), `route_landing`,
`landing_due` (0007), and since run 4 `flag_meta_user(hash, ref, now)` (flags the live meta_catalog connections of a
Facebook user's hash for review, returns tenant + connection ids) and `review_rows(ref, limit)` (the flagged
connections for ops: ids, platform, status, reason, reference); 0010 `route_account_any` (the account's most recent
connection, disconnected included: app/uninstalled) and `ops_connection_rows` (every workspace's connections for
ops); 0012 `route_account_all` (every connection of an account in every workspace, disconnected included: compliance
webhooks), `catchup_due` (connections with fulfillments or sourcing orders to retry now) and `pii_retention_due`
(connections, disconnected included, holding buyer data past their platform's retention); 0052 (2026-12-08, money
review) `recon_rows(status, limit)` (reconciliation items of every workspace for ops: ids, platform, reason, amounts,
times; never the report's text) and `dismiss_request_rows(limit)` (owners' open requests to dismiss a failed import
the channel may have paid out: link, platform, order, who, why, when).

Sales (`0006_marketplace`): channel `marketplace`, generated columns `marketplace_connection_id` / `marketplace_order_id`
from `source.marketplace` and the unique index `orders_marketplace_uidx`. Since 2026-12-05 `source.marketplace` also
carries `payment_method` (how the buyer pays the channel; `cod` = the channel collects on delivery) and
`shipping_tax_minor` (an inclusive channel tax taken out of the shipping); since 2026-12-25 `notice_version` (the Owletly
shopper notice the channel's checkout recorded on the order: the merchant's WooCommerce shop with Owletly's snippet,
D-1686; only a version the shopper pages have shown is kept, anything else is stored as none; shield reads it per
order); the API's `channel_due_minor` is derived, not stored. Books (`0006_platform_payments`): payment
method `platform`; clearing accounts `1158` / `1158.<n>` are created by connect through `Ledger.EnsureAccount`.

### 4.18 pos

**pos** — owlERP POS, the counter ([ADR-0029](../adr/0029-branches-branch-scoped-roles-and-pos.md), public beta track B3,
D-1679, D-1680). Migrations: `0001_schema`, `0002_core` (seven tables, forced RLS), `0003_split_refunds` (`returns.refund_method`
may be `split`; a partial index of the oversold sales), `0004_app` (B4: the register's bKash number and QR text, receipt paper and
footer; the sale's `late` and `late_entry_id`), `0005_provisional_numbers` (B4 review), `0006_counter_payments` (B5: an index of the
wallet TrxIDs a sale may not reuse, `reference_taken`, and of the sessions by `opened_at` for the POS day; indexes only), `0007_receipt_seller` (B9: the
sale's `seller`, the seller block of the customer's receipt, and `seller_differs`). A counter sale is a sales order
(`sales.orders`, channel `pos`, `source.pos_sale_id`): pos keeps what the till needs on top of it — the register, the
session, the payments as taken (record-only, D-587) and the change. Money is `*_minor bigint` + `currency`; quantities
`numeric(18,4)`; every timestamp comes from the application clock. Intra-schema FKs are composite on `(tenant_id, id)`;
ids of other modules are soft references. **No customer name or phone is stored** (the order and the contact hold them).
Module doc: [`modules/pos.md`](modules/pos.md) §4.

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `pos.registers` | A till of a branch: code, name, receipt header and footer, `receipt_width_mm` (58, 80) and `receipt_owletly_footer` (B4), `allow_negative`, `payment_methods` (cash, merchant_bkash_qr, merchant_card_terminal, merchant_nagad), the merchant's own `bkash_merchant_number` and `bkash_qr_payload` the till shows (B4, record-only), `next_sale_no` (gapless receipt numbers under the row lock), `version`, `archived_at`. | unique `(tenant_id, code)`; uuid refs: `branch_id`, `warehouse_id` (stock) | forced |
| `pos.sessions` | A cashier's shift: status (open, closed), currency, opening float, opened / closed by, expected and counted cash, variance, close note, the variance's journal entry. | one open session per register (partial unique index); FK `registers`; CHECK closed ⇒ counted, expected and variance; uuid refs: `branch_id`, `opened_by` / `closed_by` (identity), `variance_entry_id` (books) | forced |
| `pos.sales` | A counter sale: the till's `client_id`, receipt `number`, the order, totals, paid, tendered, change, refunded, `oversold` with `oversold_product_ids[]`, cashier, the till's `sold_at` (within its session, B4), `late` (synced after its session closed: the session's cash restated) and `late_entry_id`, the till's `provisional_number` (the offline receipt it printed first, B4 review; indexed for `?number=`); `seller` (jsonb, B9: the seller block of the customer's receipt — the workspace name and the branch's name, address, BIN, trade licence and phone as the till printed them, or as the branch was read at recording for a sale sent without one — so a reprint is the receipt the customer holds; NULL on rows recorded before 0007, whose receipt reads the branch at print time) and `seller_differs` (B9 review: the printed block was not the branch as read at recording, flagged for the manager) | unique `(tenant_id, register_id, client_id)` and `(tenant_id, register_id, number)`; FKs `registers`, `sessions`; uuid refs: `order_id` (sales), `contact_id` (crm), `branch_id`, `warehouse_id` (stock), `cashier_id` (identity), `late_entry_id` (books) | forced |
| `pos.sale_lines` | The lines as the order priced them: product, SKU, name, qty, unit price, discount, line total, VAT rate and amount. | unique `(tenant_id, sale_id, position)`; FK `sales` (cascade); uuid ref `product_id` (stock) | forced |
| `pos.payments` | Money taken (`payment`) or paid back (`refund`, `refund_of` the payment, `return_id`): method, applied amount, tendered, the reference (bKash TrxID, approval code; passed to books as the payment's `statement_ref`, B5), the books method and reference and the books payment. | unique `(tenant_id, books_method, books_ref)`; index of the wallet references `(tenant_id, method, upper(reference))` (0006); FKs `sales`, `sessions`, `returns`; CHECK refund ⇔ `return_id` and `refund_of`; uuid ref `books_payment_id` (books) | forced |
| `pos.returns` | A counter return: the till's `client_id`, the sales return and its number, the refund and its method (`split` when it went back by several: the refund payments hold each part), restock, reason, the lines (jsonb `[{product_id, qty}]`), cashier. | unique `(tenant_id, register_id, client_id)`; FKs `sales`, `sessions`; uuid refs: `sales_return_id` (sales), `branch_id` (stock), `cashier_id` (identity) | forced |
| `pos.cash_movements` | Cash paid into or out of the till: kind (in, out), amount, reason, the optional posting account and its journal entry, who. | FK `sessions`; uuid refs: `branch_id` (stock), `entry_id` (books), `created_by` (identity) | forced |

### 4.19 notify

**notify** — Owletly's own e-mail and SMS to owners and members (P2-12, A-27) and the in-app feedback (A-19). Migrations:
`0001_notify` (five tables), `0042_delivery_outcomes` (the providers' delivery outcomes: `bounced`, `complained`; no new
table) and `0071_feedback_triage` (`feedback_clusters`, the automatic triage). Every table has forced RLS. `messages`,
`feedback` and `feedback_screenshots` are tenant tables whose `tenant_id` may be NULL for a platform row (an operator's
invitation, the team's copy of feedback, an operator's own feedback): the tenant policy never matches NULL, so only a
platform transaction (`app.bypass_rls`) sees those rows. `suppressions` and `feedback_clusters` are global (no
`tenant_id`) with a `platform_all` policy gated on `app.bypass_rls`. Addresses are kept as an HMAC (`OWLETLY_PII_PEPPER`)
plus a masked hint where they outlive a message. Module doc: [`modules/notify.md`](modules/notify.md). (Section added
2026-12-25 with the track B9 review.)

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `notify.feedback` | In-app feedback from the console, ops, checkout or the API: kind (bug, idea, question, other), severity, text, page, app and version, locale, user agent, the reporter's name and e-mail, triage (status, assignee, `bug_ref` `BUG-NNNN`, note, who and when), forwarded to the team. | uuid refs: `user_id` (identity) | forced (NULL `tenant_id`: platform only) |
| `notify.feedback_clusters` | The automatic triage's groups of feedback (0071): title, area, kind, severity and why, team, status (to `released`), report, reporter, workspace and duplicate counts, assignee, `bug_ref`, a person's override (pinned against the triage), escalation, digest, first and last seen. | — | forced (global, `platform_all`) |
| `notify.feedback_screenshots` | One screenshot of a feedback (PNG, JPEG or WebP), bytes in the database. | PK = FK feedback (cascade) | forced (NULL `tenant_id`: platform only) |
| `notify.messages` | Every e-mail and SMS Owletly sent or held: channel, template, category, locale, recipient (and its hash), member, subject and bodies, status (queued to delivered, failed, suppressed, skipped, simulated, bounced, complained) and why, provider and reference, segments, attempts, `not_before` (quiet hours), the event it came from; `links` (0072): a template's capability links while the message may still be sent (the bodies hold a placeholder), NULL once it is final. | unique `(tenant, channel, dedupe_key)`; uuid refs: `recipient_user_id` (identity) | forced (NULL `tenant_id`: platform only) |
| `notify.preferences` | A member's choices per workspace: e-mail and SMS per category, the verified SMS phone and a pending verification (code digest, expiry, attempts), quiet hours, urgent bypass, locale. | unique `(tenant_id, user_id)`; uuid ref: `user_id` (identity) | forced |
| `notify.suppressions` | Addresses no message goes to, for every workspace (a hard bounce, a complaint, an unsubscribe, an operator's entry, an invalid address): the address's HMAC and a masked hint, reason, detail, expiry. | unique `(channel, address_hash)` | forced (global, `platform_all`) |

### 4.20 pilot

**pilot** — the owner-controlled autopilot (owlKEEPER, beta track C, [ADR-0030](../adr/0030-agent-runtime-and-owner-policies.md)).
Migrations: `0001_schema.sql` (the schema; tasks C1 and C2, 2026-12-25), `0002_policies.sql` (the owner policies; task
C3, 2026-12-25), `0003_policy_owner_held.sql` (task C3 review), `0004_proposals.sql` (the runtime's proposals; task C4,
2026-12-25), `0005_approvals.sql` (the approvals inbox and the approvers' links; task C5, 2026-12-25: also adds the
proposal statuses `rejected` and `expired`, and `pilot.due_approvals`, the expiry sweep's `SECURITY DEFINER` id list),
`0006_safety.sql` (the dry run's digest and the safety stops; tasks C6 and C7, 2026-12-25: `pilot.stops`; the anomaly
stop's pause on `pilot.policies` — `paused_at`, `paused_reason`, `paused_detail`, `paused_incident`; `pilot.approvals.policy_by`;
and `pilot.digest_workspaces`, the digest's `SECURITY DEFINER` id list of the workspaces with activity). The
action catalogue is code (`pilot/catalogue.go`), so are the rules that propose (`pilot/rules.go`), and the agent principal
is a row of `identity.api_keys` (§4.1). pilot never writes another schema: every change it makes is one call of the owning
module's REST route as the agent principal.
Module doc: [`modules/pilot.md`](modules/pilot.md).

| Table | Purpose | Keys, parents and uuid references | RLS |
|---|---|---|---|
| `pilot.policies` | The owner policies (task C3): per catalogue action (`action`) for the whole workspace (`branch_id` NULL) or one branch (a soft reference to `stock.branches`; a branch's row is bounded by the workspace's: the lower mode, both sets of limits, both quiet hours), the `mode` (`off`, `dry_run`, `suggest`, `approve`, `act`), the limits in `currency` minor units (`max_amount_minor` per action, `daily_count` and `daily_amount_minor` per calendar day in the workspace's zone: over the whole workspace for its row, over that branch for a branch's), the quiet hours (`quiet_start`, `quiet_end`, `HH:MM` in the workspace's zone), the last dry run (`dry_run_started_at`, `dry_run_ended_at`: seven days of it before `act`, D-1681; cleared when the policy is switched off, stopped or a limit is lifted), an owner's override of it (`act_override_at`, `act_override_by`), `owner_held` (0003: last written by an owner or admin, so a branch-scoped caller may only make the row stricter and may not remove it; rows from before 0003 are held), the anomaly stop's pause (0006, task C7, the workspace's row only: `paused_at`, `paused_reason` `anomaly_day_count` / `anomaly_day_amount` / `anomaly_single_amount`, `paused_detail` the numbers behind it, `paused_incident` the ops incident's code; a paused row runs at off in every branch until an owner or admin resumes it, the mode and limits kept), `version`, who created and changed it. No row = off (every action ships off). The hard rules — money out never `act` above the two-step threshold, `act` only on the ERP tier and above — are code (`pilot/policy.go`). | unique `(tenant_id, action, branch_id)` NULLS NOT DISTINCT; the quiet pair both or neither and not equal; the override pair both or neither; positive limits | forced |
| `pilot.proposals` | What the autopilot proposed (task C4): a deterministic `rule` turned one source event (`source_event_id`, `source_event_type`) into one catalogue `action` with its `input` (valid against the action's schema; ids and fixed text only) about `subject` (the order, purchase order, draft or conversation), in `branch_id` (soft, `stock.branches`; NULL = no branch), weighed at `amount_minor` / `currency` (NULL: the proposal carries none, so a money-out action is never `act`). The owner policy's decision on the row: `mode`, `outcome` (`act`, `approve`, `suggest`, `refused`; in dry run what would have happened), `dry_run`, `two_step`, `reasons`, `not_before` (quiet hours), `policy_id` / `policy_version`. What became of it: `status` (`queued`, `executing`, `executed`, `failed`, `refused`, `awaiting_approval`, `suggested`, `dry_run`, `skipped`; 0005: `rejected` and `expired`, an approval a person rejected or nobody answered), `agent_id` (soft, `identity.api_keys`), `http_status`, `replayed`, `error` (the refusal or the command's problem, never an internal detail), `attempts`, `started_at` (the idempotency key's 24 hours run from it), `executed_at`. A policy that is off writes no row. Never deleted by pilot. | unique `(tenant_id, rule, dedupe_key)` (a redelivered event proposes nothing more); the amount pair both or neither; indexes by creation time, by action and day (the limits' usage) and on the open statuses | forced |
| `pilot.approvals` | The approvals inbox (task C5): one row per proposal the owner policy sent for a person's approval (`proposal_id`), with what the approver weighs — `action`, `branch_id` (soft, `stock.branches`), `money_out`, `two_step` (money out above the two-step threshold, or of an unknown amount: approved only in a session with two-step login), `amount_minor` / `currency` — and the decision, made once: `status` (`pending` → `approved`, `rejected` or `expired`), `expires_at` (24 hours), `decided_at`, `decided_by` (soft, `identity.users`) and `decided_by_name`, `decided_via` (`console`, `link`, `expiry`), `reason`; `notified_at` (the approvers were sent their links), `policy_by` (0006, task C7: soft, `identity.users`, the last writer of the workspace policy that let the autopilot ask; with two or more owners and admins a two-step approval is approved by someone else), `version`. Approved: the proposal is queued and runs as the agent principal after its policy is decided again; rejected or expired: the proposal says so and the day's budget it held is released. | unique `(tenant_id, proposal_id)`; `(tenant_id, proposal_id)` references `pilot.proposals` (same module); the amount pair both or neither; decided exactly when not pending; indexes by creation time and on the pending expiries | forced |
| `pilot.approval_links` | Each approver's link to an approval (task C5), sent by notify's `pilot_approval` email and SMS: `approval_id`, `user_id` (soft, `identity.users`: an owner or admin when it was sent), `expires_at` (the approval's), `used_at` and `decision` (`approve`, `reject`: single use). The token is never stored: it is the row's id, the workspace and the expiry signed with the link secret, so a retried notification sends the same link. | unique `(tenant_id, approval_id, user_id)`; `(tenant_id, approval_id)` references `pilot.approvals`; used exactly when it has a decision | forced |
| `pilot.stops` | Every one-tap stop of the autopilot (task C7: `POST /v1/pilot/stop`, the console's button or the digest's signed link): `stopped_by` (soft, `identity.users`) and `stopped_by_name`, `via` (`console`, `link`), `reason`, `flag_before` (the workspace's own override of `pilot.enabled` before it: `on`, `off`, `unset`, so a release restores exactly that and never switches on an autopilot the platform had not), `policies_off` (how many policies it switched off), and the release by an owner (`released_at`, `released_by`; the policies stay off). | unique `(tenant_id, id)`; released both or neither; index by creation time | forced |

## 5. Cross-module references

All of these are plain `uuid` (or text ref) columns with **no foreign key** (D-048). The owner is the module that mints the
id; the referencing module stores the id plus whatever snapshot it needs *at that moment* (name, SKU, price, address) and
resolves anything else through a port (contract §7) or learns of changes through events (event-catalog §4).

| Id | Owner | Referenced by (tables) |
|---|---|---|
| `tenant_id` | platform | every module (FK to `platform.tenants` is allowed and used) |
| `contact_id` | crm | `sales.orders`, `shield.assessments / verifications / local_outcomes / blacklist_reports`, `closer.conversations / purchases / broadcast_recipients`, `live.claims / comments`, `pulse.attributions / carts / conversations / touches / order_economics`, `play.vouchers / plays / play_links`, `try.share_links`, `books.invoices / payments / journal_lines`, `checkout.links`, `pos.sales` |
| `product_id`, `parent_product_id`, `gift_product_id` | stock | `pos.sale_lines`, `sales.order_lines / return_lines`, `live.code_mappings / claims / comments`, `closer.purchases`, `play.prizes / vouchers`, `try.assets / sessions / share_links`, `books.invoice_lines`, `sales.orders` (gift) |
| `warehouse_id` | stock | `sales.order_lines`, `pos.registers / sales` |
| `branch_id` | stock (`contracts.DefaultBranchID` for the default branch) | `sales.orders`, `books.journal_lines`, `pos.registers / sessions / sales / returns / cash_movements` |
| `reservation_ref` (text `order:<id>[:r<v>\|:d<v>]` or `live:<comment_id>`) / `reservation_id` | stock | `sales.orders`, `live.claims`, `checkout.links`, `stock.operations` (intra) |
| `order_id` | sales | `pos.sales`, `books.invoices / payments / order_marks`, `shield.*` (8 tables), `checkout.links / submissions / online_payments / consents`, `closer.conversations / purchases`, `pulse.* (5 tables)`, `play.vouchers`, `live.claims`, `crm.order_refunds` |
| `ref_id` (+ `ref_type`, e.g. `sales.order`) | the entity being paid (sales for order prepayments and, since 2026-12-02, shield's advance fees: purpose `advance_fee`, ref the order) | `payments.attempts` (polymorphic: `ref_type` names the owner, no FK) |
| `attempt_id`, `paid_attempt_id`, `payment_attempt_id` | payments | `checkout.online_payments`, `sales.online_refunds`, `shield.advance_payments.payment_attempt_id`, `shield.advance_payment_attempts` (plus payments' own `refunds`, `disputes`, `settlement_lines`, `webhook_events`) |
| `refund_id` | payments | `sales.online_refunds` |
| `invoice_id` | books | `sales.orders` (set by the `books.invoice.issued` handler) |
| `risk_assessment_id` | shield | `sales.orders` (set by the `shield.assessment.completed` handler) |
| `conversation_id` | closer | `pulse.conversations / carts / touches / attributions / order_economics` |
| `link_id` / `jti` | checkout | `live.claims.link_id`, `shield.advance_payments.link_jti`, `pulse.carts.jti` |
| `user_id` (`owner_user_id`, `assignee_user_id`, `sender_user_id`) | identity | `crm.contacts / deals / activities`, `closer.conversations / messages`, `billing.notifications.recipients` (owner user ids), `edu.progress / quiz_attempts / course_completions / activity_days / tip_dismissals` (the learner) |
| `vendor_contact_id` / `supplier_id` | crm | `stock.purchase_orders / reorder_rules`, `books.invoices` |
| `phone_hmac` + `pepper_version` | platform PII helper (ADR-0010) | `crm.contacts`, `checkout.submissions` (hmac only), and in shield `assessments`, `local_outcomes`, `blacklist_reports`, `courier_history_cache` and the three `network_*` tables |
| event ids (`source_event_id`, `event_id`) | platform outbox | `sales.order_payments / peer_modules`, `books.order_marks` (consumer idempotency) |
| provider ids (`provider_ref`, `provider_refund_id`, `provider_dispute_id`, `provider_settlement_id`, `external_account_id`, `provider_customer_id`, `provider_subscription_id`, `provider_invoice_id`, provider `event_id`, `provider_tax_rates.provider_id`) | the payment provider (bKash, Nagad, Stripe) | `payments.*`, `billing.*` (never joined: they are looked up through the provider's API or the `SECURITY DEFINER` routing functions) |

## 6. Volume, retention and partitioning

| Table | Growth driver | Plan |
|---|---|---|
| `closer.messages`, `live.comments` | chat and live bursts (PRD v2 §8.2: 300 msg/s burst at H1) | monthly range partitions on `created_at` when > ~50M rows; retention per tenant setting (`message_retention_days`, default 730, job `closer.retention_purge`); live comments retained with the session (purge job open, live.md §12) |
| `platform.outbox` | every event | delete published rows after 7 days (archive first if needed) |
| `platform.jobs` | every job | delete `done` after 7 days, `dead` after 30 days (after review) |
| `platform.inbox` | per consumer × event | delete `processed` older than the JetStream duplicate/replay window + margin (30 days) |
| `platform.audit_log` | privileged actions | keep 7 years; partition yearly; the daily `ops.audit_retention` deletes older rows through `platform.prune_audit_log(cutoff)`, which never deletes younger ones (platform `0004_audit_prune.sql`, BUG-0132) |
| `shield.network_*`, `hook_routes` | network outcomes | purged daily past `network_max_age_days` (730) by `shield.purge_network` |
| `books.journal_lines`, `books.account_balances` | postings (≈ 3–6 entries per COD order) | never deleted; partition `journal_lines` by year past ~10⁸ lines; reports read `account_balances` |
| `stock.moves` | ~3 per order | partition by month past ~10⁷ rows |
| `pulse.order_economics`, `pulse.ad_spend_daily` | one per order / ad-day | no partitioning needed in v0.x |
| `payments.attempts`, `payments.refunds` | one attempt per payment try (prepaid orders only: cash on delivery creates none) | no partitioning needed in v0.x; kept (they back ledger postings and refunds) |
| `payments.webhook_events` | every provider delivery (Stripe sends several per payment), digest only | grows without bound today: **no retention job yet** (payments.md §12); proposed: a job that drops processed rows older than the provider's replay window plus margin (30 days, like `platform.inbox`) before any live rail opens |
| `billing.webhook_events`, `billing.dunning_events`, `billing.notifications` | per subscription event and dunning step | small (≈ tens of rows per tenant per year); keep with the subscription |
| `billing.invoices`, `billing.credit_notes`, `billing.tax_profiles` | one invoice per billing period, one credit note per recorded refund | **never deleted**: tax documents and the revenue report depend on them (the conservative default for Bangladeshi financial records is 12 years, [`kb/legal`](../legal/bangladesh-payments-and-bkash.md) R16); the platform-wide revenue and tax reports scan them by `(rail, issued_at)` / `(rail, paid_at)` |
| `billing.fx_rates`, `billing.provider_tax_rates` | one row per currency pair and date entered by an operator; one per Stripe tax rate | tiny, platform-level, kept |
| `shield.advance_payment_attempts` | one row per payments attempt per advance (a shopper who retries adds rows) | small; kept with the advance it belongs to |

Retention jobs listed as "open" are tracked in the module documents' §12.

## 7. Changing the model

1. Write the migration in your module (`NNNN_description.sql`), following §3 and the runbook
   [`migrations.md`](../runbooks/migrations.md). Migrations already applied on shared databases are never edited (the
   runner records a checksum: `owletly migrate verify` / `make migrate-verify` fails on drift, and `migrate up --strict`
   or `OWLETLY_MIGRATE_STRICT=1` refuses to run over it, BUG-0094); add the next number.
2. Update your subsection in §4 (table list, diagram) and your module document §4 in the same pull request.
3. If the change affects another module (new event field, snapshot field), update
   [`event-catalog.md`](event-catalog.md) and tell the consumer team in the PR.
4. Breaking changes follow expand → migrate → contract across at least two releases.
5. Regenerating this file's tables: the table list is derived from `pg_class` / `pg_constraint` / `pg_index` of a migrated
   database; a `scripts/kb-lint` check (README §7) should compare the table count and names against the migrations.
