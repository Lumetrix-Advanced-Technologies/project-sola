# Sola — Data model

> Status: **Living** · Owner: Architecture (conventions, platform section) + each module team (its own
> section) · Created 2026-11-18
> Binding rules: contract §5 and ADR-0003, ADR-0007, ADR-0008, ADR-0010. §2 documents the platform schema
> **as implemented** in `services/core/internal/platform/migrations/0001_platform.sql`; §4 lists **planned**
> module tables that module teams refine (and mark *implemented*) in the same PR as their migrations.

Contents: 1 Schema map · 2 Platform schema (implemented) · 3 Conventions · 4 Module schemas (planned) ·
5 Cross-module references · 6 Volume, retention and partitioning · 7 Changing the model

---

## 1. Schema map

One PostgreSQL 17 database (`pgvector/pgvector:pg17`), one schema per module plus `platform`. Extensions:
`pgcrypto`, `citext`, `pg_trgm`, `vector` (created by the platform migration and, in dev, in `template1`
so throw-away test databases inherit them).

```mermaid
flowchart TB
    platform["platform<br/>tenants, tenant_modules, module_settings, feature_flags,<br/>kill_switches, outbox, inbox, jobs, audit_log,<br/>incidents, idempotency_keys, schema_migrations"]
    identity["identity<br/>users, memberships, api_keys, companies"]
    books["books<br/>accounts, journal_entries, journal_lines,<br/>invoices, payments, tax_rules, periods"]
    stock["stock<br/>products, variants, price_rules, warehouses,<br/>stock_moves, reservations, purchase_orders"]
    crm["crm<br/>contacts, channel_identities, deals"]
    sales["sales<br/>quotes, orders, order_lines, status history"]
    shield["shield<br/>assessments, verifications, parcels,<br/>network_* (cross-tenant, HMAC keyed)"]
    checkout["checkout<br/>links, submissions"]
    closer["closer<br/>conversations, messages, knowledge_chunks"]
    live["live<br/>sessions, code_mappings, comments, locks"]
    pulse["pulse<br/>ad_spend_daily, attributions, profit_daily"]
    tryx["try<br/>assets"]
    play["play<br/>campaigns, plays, vouchers"]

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
```

Arrows mean "has `tenant_id` referencing `platform.tenants`"; there are **no** foreign keys between module
schemas (D-048) — modules reference each other's entities by id through ports and events.

## 2. Platform schema (implemented)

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
| `platform.jobs` | `SKIP LOCKED` job queue | `kind`, `tenant_id`, `payload jsonb`, `status` pending/running/done/failed/dead, `run_at`, `attempts`, `max_attempts` (default 10), `unique_key` (unique while pending/running/failed), `every_ms` (periodic), `locked_by`, `locked_at`, `finished_at` |
| `platform.audit_log` | append-only audit | `actor_type` user/api_key/system/platform_admin, `actor_id`, `actor_name`, `action`, `resource`, `resource_id`, `before`/`after jsonb`, `ip`, `request_id`, `at`; triggers block UPDATE/DELETE/TRUNCATE |
| `platform.incidents` | ops incidents | `code` `INC-NNNN` from a sequence; `severity` sev1–sev4; `status` investigating/identified/monitoring/resolved; `module_id`, `summary`, `timeline jsonb`, `root_cause`, `opened_by`, `opened_at`, `resolved_at` |
| `platform.idempotency_keys` | HTTP idempotency (24 h) | PK `(scope, key)`; `method`, `path`, `request_hash`, `status_code` (0 = in progress), `response_body bytea`, `response_headers`, `expires_at` |

Functions:

| Function | Purpose |
|---|---|
| `platform.enable_tenant_rls(regclass)` | checks the table has `tenant_id`; `ENABLE` + `FORCE` RLS; (re)creates policy `tenant_isolation` with `USING`/`WITH CHECK` `tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid OR current_setting('app.bypass_rls', true) = 'on'` |
| `platform.current_tenant_id()` | `nullif(current_setting('app.tenant_id', true), '')::uuid` — use in defaults/queries instead of re-deriving |
| `platform.touch_updated_at()` | `BEFORE UPDATE` trigger function that sets `updated_at = now()` |

Roles: the migration runner creates `sola_app` (`NOLOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE`)
and grants it DML; the runtime pool runs `SET ROLE sola_app` on every connection (dev/test). Production role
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

## 4. Module schemas (planned)

Sketches give the main tables and the columns that matter for cross-module behaviour. Module teams own their
section: refine it, mark tables **implemented** with the migration file name, and keep it current.

### 4.1 identity

| Table | Tenant? | Key columns | Status |
|---|---|---|---|
| `identity.users` | global (no RLS; accessed by identity auth code via platform tx) | `email citext` unique, `name`, `password_hash` (argon2id), `mfa_secret_enc`, `status`, `last_login_at`, `is_platform_admin` | planned |
| `identity.memberships` | yes | `user_id`, `roles text[]` (owner/admin/accountant/sales/warehouse/marketer/viewer); `UNIQUE (tenant_id, user_id)` | planned |
| `identity.api_keys` | yes | `prefix`, `key_hash` (SHA-256), `roles text[]`, `created_by`, `last_used_at`, `revoked_at` | planned |
| `identity.companies` | yes | legal entities for multi-company books: `name`, `bin` (VAT registration), `address jsonb`, `currency` | planned |
| `identity.refresh_tokens` | global | `user_id`, `token_hash`, `expires_at`, `rotated_from`, `revoked_at` | planned |

### 4.2 books

| Table | Key columns | Notes |
|---|---|---|
| `books.accounts` | `company_id`, `code` (`UNIQUE (tenant_id, company_id, code)`), `name`, `type` asset/liability/equity/income/expense, `parent_id`, `is_control` | seeded from the country-pack COA template (e.g. 1120 AR, 1131 courier receivable, 1150 bKash clearing, 2210 VAT payable, 2310 customer advances) |
| `books.journal_entries` | `company_id`, `entry_date`, `posted_at`, `source_module`, `source_ref` (`UNIQUE (tenant_id, source_module, source_ref)`), `memo`, `reverses_entry_id`, `reversed_by_entry_id` | immutable (ADR-0008) |
| `books.journal_lines` | `entry_id`, `account_id`, `debit_minor ≥ 0`, `credit_minor ≥ 0`, `currency`, `CHECK ((debit_minor = 0) <> (credit_minor = 0))` | deferred constraint trigger `journal_balanced`; no UPDATE/DELETE grants |
| `books.fiscal_periods` | `company_id`, `starts_on`, `ends_on`, `status` open/closed | postings into closed periods rejected |
| `books.tax_rules` | `country`, `code`, `rate_bp` (basis points), `inclusive`, `effective_from`, `effective_to` | from the country pack, versioned by date (ADR-0019) |
| `books.invoices` / `books.invoice_lines` | `number` (gapless series), `order_id` (no FK), `contact_id`, totals `_minor`, `currency`, `status` issued/paid/credited; lines with `tax_rule_id`, `line_total_minor` | `InvoiceFromOrder(OrderSnapshot)` |
| `books.credit_notes` (+ lines) | `invoice_id`, reason (refusal, return) | reversal of revenue/VAT |
| `books.payments` / `books.payment_allocations` | `method` cod_courier/bkash/nagad/bank/cash, `amount_minor`, `external_ref` (wallet `trx_id`, unique per tenant+method) | `RecordPayment` |
| `books.fx_rates` | `base`, `quote`, `rate numeric(18,8)`, `as_of` | |
| `books.account_balances` | per account/period/currency running balances | maintained incrementally; rebuildable |

### 4.3 stock

| Table | Key columns | Notes |
|---|---|---|
| `stock.products` | `sku` (`UNIQUE (tenant_id, sku)`), `name`, `description`, `attributes jsonb`, `base_price_minor`, `currency`, `off_season_behaviour` (show/hide/pre_order), `archived_at`, `version` | |
| `stock.product_variants` | `product_id`, `sku`, `size`, `color`, `price_delta_minor` | variant-level stock |
| `stock.price_rules` | `product_id` or category, `kind` season/event, `months int[]` **or** `starts_on/ends_on`, `event_key` (country-pack calendar), `price_minor`, `priority` | season ranges may wrap the year end (Nov–Feb, BUG-0009); overlapping events rejected at write time |
| `stock.warehouses`, `stock.locations` | `name`, `address jsonb`, `delivery_zone` | |
| `stock.stock_levels` | `product_id`/`variant_id`, `warehouse_id`, `on_hand numeric(18,4)`, `reserved numeric(18,4)`, `version` | hot rows during live sales — keep transactions tiny |
| `stock.reservations` | `ref` (`UNIQUE (tenant_id, ref)`, e.g. `order:<id>`, `live:<comment_id>`), `lines jsonb`, `expires_at`, `status` active/committed/released/expired | `Reserve/Release/Commit` |
| `stock.stock_moves` | `kind` receipt/outgoing/return/adjustment/transfer/write_off, `product_id`, `qty`, `unit_cost_minor`, `currency`, `ref`, `done_at` | valued moves feed books (COGS/inventory) |
| `stock.lots`, `stock.serials` | lot/serial tracking where enabled | |
| `stock.suppliers`, `stock.purchase_orders`, `stock.purchase_order_lines`, `stock.reorder_rules` | purchasing | |
| `stock.product_embeddings` | `product_id`, `embedding vector(384)`, `embedding_model`, `content_hash` | retrieval (ai.md §5) |

### 4.4 crm

| Table | Key columns | Notes |
|---|---|---|
| `crm.contacts` | `name`, `phone_e164`, `phone_hmac`, `email`, `address jsonb`, `district`, `tags text[]`, `archived_at`; **`UNIQUE (tenant_id, phone_e164)`** | fixes BUG-0005 (global unique phone) |
| `crm.channel_identities` | `contact_id`, `channel` messenger/instagram/whatsapp, `external_id`; `UNIQUE (tenant_id, channel, external_id)` | `UpsertByChannelIdentity` |
| `crm.pipelines`, `crm.stages`, `crm.deals` | B2B/wholesale pipeline: `contact_id`, `stage_id`, `value_minor`, `currency`, `owner_user_id` | |
| `crm.activities` | notes, calls, tasks on contacts/deals | |

### 4.5 sales

| Table | Key columns | Notes |
|---|---|---|
| `sales.quotes` / `sales.quote_lines` | `contact_id`, `valid_until`, `status` draft/sent/accepted/expired | quote → order |
| `sales.orders` | `number`, `contact_id`, `channel`, `status` (contract §7 lifecycle), `phone_e164` + `address jsonb` snapshots, `subtotal_minor`, `discount_minor`, `tax_minor`, `delivery_charge_minor`, `total_minor`, `paid_minor`, `currency`, `voucher_code`, `confirmed_at`, `dispatched_at`, `delivered_at`, `cancelled_at`, `courier`, `tracking_id`, `reservation_ref`, `version` | fixes BUG-0006/0010 |
| `sales.order_lines` | `order_id`, `product_id`/`variant_id` (no FK), `sku`, `name` snapshots, `qty`, `unit_price_minor`, `discount_minor`, `tax_rule_code`, `line_total_minor`, `price_rule` (from `Quote.Rule`) | per-line stock, COGS and VAT |
| `sales.order_status_history` | `order_id`, `from_status`, `to_status`, `reason`, `actor`, `at` | every transition; emits `sales.order.<status>` |

### 4.6 shield (tenant tables and network tables)

Tenant tables (RLS):

| Table | Key columns |
|---|---|
| `shield.assessments` | `order_id`, `model_version`, `score`, `decision`, `decision_basis`, `probability double precision`, `confidence double precision`, `reasons jsonb`, `inputs jsonb` (snapshot, no raw phone), `settings_version`, `created_at` |
| `shield.verifications` | `order_id` unique, `state` (fraud-scoring.md §10), `attempt`, timers, `override_reason` |
| `shield.voice_calls` | `verification_id`, `attempt`, `provider_call_id` (unique), `outcome`, `digits`, `transcript` (optional) |
| `shield.advance_fees` | `order_id`, `amount_minor`, `currency`, `mode`, `wallet_provider`, `payment_id`, `trx_id` (`UNIQUE (tenant_id, wallet_provider, trx_id)`), `status`, `expires_at`, `paid_at` |
| `shield.parcels`, `shield.parcel_events` | `order_id`, `courier`, `tracking_id` (unique per courier), `consignment_id`, `status`, `cod_amount_minor`, `fee_minor`, `return_fee_minor`; events from webhooks/tracking |
| `shield.settlements` | courier payout reports: `courier`, `period`, `gross_minor`, `fees_minor`, `net_minor`, lines → parcels |
| `shield.courier_history_cache` | `phone_hmac`, `provider`, `delivered`, `returned`, `fetched_at` (TTL `courier_history_cache_ttl_hours`) |
| `shield.local_outcomes` | `phone_hmac`, `dl`, `rl` (projection from sales events; merchant-local history) |

**Network tables** (D-049) — cross-tenant by design, **not** RLS tenant tables, explicitly allow-listed in the
RLS coverage test, no raw PII, no names/addresses/order contents:

| Table | Key columns | Access |
|---|---|---|
| `shield.network_outcomes` | `phone_hmac`, `pepper_version`, `contributor_tenant_id`, `outcome` delivered/refused/returned, `occurred_at` | aggregates only, via `SECURITY DEFINER` functions (fraud-scoring.md §3.7); retention 730 d |
| `shield.network_orders` | `phone_hmac`, `pepper_version`, `contributor_tenant_id`, `placed_at` | velocity aggregate only |
| `shield.blacklist_reports` | `phone_hmac`, `pepper_version`, `reporter_tenant_id`, `order_ref`, `status` unverified/verified/rejected/withdrawn, `verified_at`, `expires_at` | count of distinct verified reporters only |

### 4.7 checkout

| Table | Key columns |
|---|---|
| `checkout.links` | `jti` (unique), `purpose`, `ref`, `kid`, `expires_at`, `opened_at`, `completed_at`, `revoked_at` |
| `checkout.submissions` | `link_id`, `submitted_at`, `ip`, `user_agent`, `payload jsonb` (lines/prices shown, address entered), `order_id` |

### 4.8 closer

| Table | Key columns |
|---|---|
| `closer.channel_accounts` | `channel`, `page_id`/`waba_phone_number_id`/`ig_account_id`, credential reference (secret settings), `status` |
| `closer.conversations` | `contact_id`, `channel`, `stage` (ai.md §3.3), `assigned_user_id`, `bot_paused_until`, `last_inbound_at` (24-hour window), `last_message_at` |
| `closer.messages` | `conversation_id`, `direction` in/out, `external_id` (`UNIQUE (tenant_id, channel, external_id)`), `text`, `attachments jsonb`, `language`, `intent`, `confidence`, `provider`, `created_at` — high volume, monthly partitions |
| `closer.knowledge_chunks` | FAQ/policy chunks with `embedding vector(384)`, `embedding_model`, `content_hash` |
| `closer.message_templates` | WhatsApp templates and approval status |

### 4.9 live

| Table | Key columns |
|---|---|
| `live.sessions` | `channel_account_id`, `video_id`, `status` scheduled/live/ended, `lock_ttl_seconds`, `started_at`, `ended_at` |
| `live.code_mappings` | `session_id`, `code` (e.g. `C12`), `product_id`, `variant_id`, `max_per_customer`; `UNIQUE (tenant_id, session_id, code)` |
| `live.comments` | `session_id`, `comment_id` (unique per tenant), `from_external_id`, `text`, `parsed jsonb`, `status` received/parsed/locked/rejected/replied — high volume |
| `live.locks` | `session_id`, `comment_id`, `reservation_ref`, `link_jti`, `expires_at`, `status` active/converted/expired/released |

### 4.10 pulse

| Table | Key columns |
|---|---|
| `pulse.ad_accounts`, `pulse.campaigns`, `pulse.ads` | Meta ids, names, status |
| `pulse.ad_spend_daily` | `date`, `ad_id`, `spend_minor`, `currency`, `impressions`, `clicks`; `UNIQUE (tenant_id, ad_id, date)` |
| `pulse.attributions` | `order_id`, `campaign_id`, `ad_id`, `model` (last-touch/ref-code), `weight` |
| `pulse.profit_daily` | `date`, revenue, COGS, delivery, refusal losses, ad spend, net profit (all `_minor`) — pre-aggregated, rebuildable from events |

### 4.11 try

| Table | Key columns |
|---|---|
| `try.assets` | `product_id`, `kind` glb/usdz/image360, `storage_key` (tenant-prefixed object path), `status` processing/published/failed |
| `try.viewer_sessions` | `asset_id`, `contact_id?`, `started_at`, `duration_ms` (analytics) |

### 4.12 play

| Table | Key columns |
|---|---|
| `play.campaigns` | `kind` spin/scratch, `starts_at`, `ends_at`, `rules jsonb`, `budget_minor` |
| `play.prizes` | `campaign_id`, `label`, `probability_bp`, `stock`, `voucher_template jsonb` |
| `play.plays` | `campaign_id`, `contact_id`, `prize_id`, `played_at`; per-contact limits |
| `play.vouchers` | `code` (`UNIQUE (tenant_id, code)`), `value_minor` or `percent_bp`, `min_order_minor`, `expires_at`, `redeemed_at`, `order_id` |

### 4.13 ops

No business tables of its own: the control plane reads and writes `platform.*` through platform APIs. If
operator-specific state is needed (saved views, runbook checklists) it goes in schema `ops`.

## 5. Cross-module references

| Id | Owner | Referenced by (no FK, snapshot fields) |
|---|---|---|
| `tenant_id` | platform | every module (FK allowed) |
| `contact_id` | crm | sales (phone/address snapshot), closer, shield, play, pulse |
| `product_id` / `variant_id` | stock | sales lines (SKU, name, price snapshot), live mappings, try assets, closer facts |
| `order_id` | sales | books invoices, shield assessments/verifications/parcels, checkout submissions, pulse attributions, play vouchers |
| `reservation_ref` | stock | sales orders, live locks |
| `invoice_id` | books | sales (via `books.invoice.issued` event) |
| `jti` (link) | checkout | live locks, shield advance fees |
| `phone_hmac` | computed (platform PII helper) | shield local/network tables, crm contacts |

## 6. Volume, retention and partitioning

| Table | Growth driver | Plan |
|---|---|---|
| `closer.messages`, `live.comments` | chat and live bursts (PRD v2 §8.2: 300 msg/s burst at H1) | monthly range partitions on `created_at` when > ~50M rows; retention per tenant setting |
| `platform.outbox` | every event | delete published rows after 7 days (archive first if needed) |
| `platform.jobs` | every job | delete `done` after 7 days, `dead` after 30 days (after review) |
| `platform.inbox` | per consumer × event | delete `processed` older than the JetStream duplicate/replay window + margin (30 days) |
| `platform.audit_log` | privileged actions | keep 7 years; partition yearly |
| `shield.network_*` | network outcomes | purge older than `network_max_age_days` (730) |
| `books.journal_lines` | postings | never deleted; partition by year if needed |

## 7. Changing the model

1. Write the migration in your module (`NNNN_description.sql`), following §3 and the runbook
   [`migrations.md`](../runbooks/migrations.md).
2. Update your section in §4 (mark the table *implemented*, name the migration file).
3. If the change affects another module (new event field, snapshot field), update
   [`event-catalog.md`](event-catalog.md) and tell the consumer team in the PR.
4. Breaking changes follow expand → migrate → contract across at least two releases.
