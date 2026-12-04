---
status: "accepted"
date: 2026-11-17
decision-makers: ["Platform architect"]
consulted: ["Security reviewer", "Module leads"]
informed: ["All engineers"]
tags: [data, security, multi-tenancy, postgres]
---

# ADR-0003: PostgreSQL as system of record — schema per module, FORCED row-level security for multi-tenancy, non-superuser app role

## Context and Problem Statement

Owletly is multi-tenant SaaS: thousands of merchants (tenants) share one database cluster. PRD v1's
schema had no consistent tenant column (e.g. `customers.phone_number` was globally `UNIQUE`, so two
merchants' customers collided and leaked into each other — BUG-0005) and relied on application code
alone for isolation. A single missing `WHERE tenant_id = …` would expose one merchant's customers,
orders and ledger to another. We also need module ownership of data (ADR-0002). Which database, how do
we partition data by module, and how do we make tenant isolation hold even when application code is wrong?

## Decision Drivers

* Tenant isolation must be **defence-in-depth**: correct even if a query forgets a tenant filter.
* ACID transactions across modules (order + reservation + outbox in one tx).
* Module ownership of data must be visible and enforceable.
* Operational simplicity: one cluster, standard tooling, managed offerings available (ADR-0018 deployment).
* Must support JSONB (settings, payload snapshots), full-text search and vectors (ADR-0004).
* Superusers and roles with `BYPASSRLS` **always** bypass RLS; table owners bypass it unless the table
  has `FORCE ROW LEVEL SECURITY`. The design must not depend on a role that silently bypasses policies.

## Considered Options

* PostgreSQL 17, one database, **schema per module**, shared tables with `tenant_id` + **FORCED RLS**, app connects as a non-superuser role
* PostgreSQL, application-level tenant filtering only (no RLS)
* Database-per-tenant (or schema-per-tenant)
* MySQL/MariaDB or a distributed SQL database (CockroachDB/Yugabyte) with app-level filtering

## Decision Outcome

Chosen option: **PostgreSQL 17, schema per module, shared tables with `tenant_id`, FORCED RLS, and a
non-superuser runtime role**, because it is the only option that makes isolation a database guarantee
while keeping cross-module ACID transactions and a single operable cluster.

Binding mechanics (contract §5):

1. Each module owns schema `<module_id>` (e.g. `books.journal_entries`); platform owns `platform.*`.
2. Every tenant-owned table has `tenant_id uuid not null` as the first column after `id` and is enrolled
   with `SELECT platform.enable_tenant_rls('<schema>.<table>');`, which runs
   `ALTER TABLE … ENABLE ROW LEVEL SECURITY; ALTER TABLE … FORCE ROW LEVEL SECURITY;` and creates the
   policy
   `USING/WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid OR current_setting('app.bypass_rls', true) = 'on')`.
   The `nullif(…, '')` is required: once a transaction-local `set_config` has been used on a pooled
   connection, `current_setting('app.tenant_id', true)` returns `''` (not NULL) in later transactions and
   `''::uuid` would raise instead of matching zero rows (BUG-0017; the contract §5 text omits it).
3. Tenant code accesses data **only** via `db.InTenantTx(ctx, tenantID, fn)`, which starts a
   transaction and runs `select set_config('app.tenant_id', $1, true)` (transaction-local, so it is
   safe with connection pooling, including PgBouncer transaction mode).
4. `db.InPlatformTx(ctx, fn)` sets `app.bypass_rls = on` (transaction-local) and is reserved for
   platform and `ops` code (migrations bookkeeping, outbox relay, job claiming, cross-tenant ops views,
   Shield's network-ledger aggregation functions — see `kb/architecture/fraud-scoring.md` §3).
5. **Roles.** Migrations run as the schema-owner role. The runtime uses a dedicated role `owletly_app`
   created `NOSUPERUSER NOBYPASSRLS NOCREATEROLE NOCREATEDB`, with `USAGE` on module schemas and DML
   grants on tables. Because RLS is **forced**, even the owner role is subject to policies — but an owner
   can `ALTER TABLE … NO FORCE ROW LEVEL SECURITY` or drop policies, and a superuser bypasses RLS entirely.
   Therefore: in **dev/test** the pool may connect as the compose superuser `owletly` and run
   `SET ROLE owletly_app` on every connection (current platform `db.Open` behaviour); in **production** the
   runtime pool must **log in** as a role that is neither superuser nor table owner (e.g. `owletly_app` with
   `LOGIN`, or a login role that is a member of it), because `RESET ROLE` — reachable through any SQL
   injection — would otherwise restore the session user's privileges (BUG-0015).
6. Missing `app.tenant_id` → `nullif(current_setting(..., true), '')` is NULL → the predicate is NULL →
   **no rows visible / writes rejected** (fail closed).

### Consequences

* Good, because a forgotten tenant filter returns zero rows instead of another merchant's data.
* Good, because `WITH CHECK` stops a bug from writing a row into another tenant.
* Good, because module data ownership is visible in `\dn` and in every query (`books.` prefix).
* Good, because one cluster supports cross-module transactions and simple backups/PITR.
* Bad, because `app.bypass_rls` is a GUC any SQL session can set: isolation from *malicious SQL* relies
  on parameterised queries (no SQL injection) and on restricting `InPlatformTx` to platform/ops code.
  Hardening path (future ADR): a separate `owletly_platform` role with `BYPASSRLS` used only by the
  worker/ops pool, removing the GUC clause from policies.
* Bad, because RLS predicates add planner work; every tenant table needs an index leading with
  `tenant_id` (convention, data-model.md).
* Bad, because noisy-neighbour effects are shared; very large tenants may later need dedicated clusters
  (the tenant column makes that migration mechanical).
* Neutral, because analytics across tenants must go through platform code or a read replica/warehouse.

### Confirmation

* **RLS coverage test** (platform integration test, runs with `OWLETLY_TEST_DATABASE_URL`): query
  `pg_class` for every table in module schemas that has a `tenant_id` column and assert
  `relrowsecurity AND relforcerowsecurity` and that a policy exists. Fails CI on any unenrolled table.
* **Cross-tenant leak test** (`testkit`): create tenants A and B, insert via `InTenantTx(A)`, assert
  `InTenantTx(B)` sees zero rows and cannot update/insert A's rows, for every module's main tables.
* **No-tenant fail-closed test**: a query outside `InTenantTx` returns zero rows.
* **Role test**: at startup in `prod`, owletly-core checks **both** `current_user` and `session_user`
  (`select rolname, rolsuper, rolbypassrls from pg_roles where rolname in (current_user, session_user)`)
  and that `session_user` owns no table in module schemas; it refuses to start if any check fails (logged
  + `/readyz` fails). Checking only `current_user` is defeated by `SET ROLE` from a superuser or owner
  session (BUG-0015).
* Code review + grep lint: `InPlatformTx` may only appear under `internal/platform/**` and
  `internal/modules/ops/**` (and Shield's network-ledger store, explicitly allow-listed).

## Pros and Cons of the Options

### PostgreSQL, schema per module, forced RLS, non-superuser role

* Good, because isolation enforced by the database, fail-closed.
* Good, because cross-module ACID, mature tooling, managed offerings (RDS/Cloud SQL/Azure/Neon/Supabase).
* Good, because pgvector, JSONB, FTS, `SKIP LOCKED` (ADR-0004, ADR-0006) in one engine.
* Bad, because RLS must be understood by every engineer (documented in data-model.md, tested).

### Application-level filtering only

* Good, because simplest; no GUC plumbing.
* Bad, because one missed predicate = cross-tenant breach (exactly BUG-0005's failure class).

### Database- or schema-per-tenant

* Good, because strongest isolation and easy per-tenant restore.
* Bad, because thousands of schemas/databases make migrations, connection pooling and cross-tenant
  network features (Shield reputation) operationally painful.
* Bad, because conflicts with schema-per-module ownership (two partitioning axes).

### MySQL / distributed SQL

* Good, because horizontal write scaling (distributed SQL).
* Bad, because no equivalent of forced RLS (MySQL) or immature RLS support; no pgvector; higher cost and
  operational complexity for a problem we do not yet have.

## More Information

* Contract §5. Data conventions: `kb/architecture/data-model.md`. Security: `kb/architecture/security.md` §3.
* Fixes in design: BUG-0005 (global unique phone), contributes to BUG-0004 (PII placement).
* PostgreSQL docs, "Row Security Policies" (`ALTER TABLE … FORCE ROW LEVEL SECURITY`; superusers and
  `BYPASSRLS` roles always bypass).
* Decision log: D-003, D-004.
