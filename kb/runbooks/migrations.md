# Runbook — Database migrations

> Status: **Living** · Owner: Platform · Created 2026-11-18 · Rules: contract §5, D-036, ADR-0003, data-model §3 and §7
> Implementation: `services/core/internal/platform/migrate` (runner), `…/platform/migrations` (platform schema),
> `internal/modules/<id>/migrations` (module schemas).

Contents: 1 How migrations work · 2 Running them · 3 Writing a migration · 4 Safe-change patterns ·
5 Testing · 6 Production deploy checklist · 7 When something goes wrong

---

## 1. How migrations work

| Rule | Detail |
|---|---|
| Location | Platform: `internal/platform/migrations/NNNN_name.sql`. Module `<id>`: `internal/modules/<id>/migrations/NNNN_name.sql`, embedded (`embed.FS`) and returned by `Module.Migrations()` |
| File name | `^(\d{4})_([a-z0-9_]+)\.sql$`, numbers start at `0001` and increase; one number = one file |
| Direction | **Forward-only.** There are no down migrations. A mistake is corrected by a new migration |
| Atomicity | Each file runs in **one transaction** and is recorded together with its checksum in `platform.schema_migrations(module, version, name, checksum, applied_at, duration_ms)` |
| Order | The platform schema first, then modules in topological `DependsOn` order (overview.md §4); within a module by number |
| Idempotent runs | Re-running applies nothing new |
| Edited applied file | Detected by checksum: reported as `modified` and logged, **never re-run**. `owletly migrate verify` (`make migrate-verify`) exits 1 when an applied file is `modified` or `missing`; `owletly migrate up --strict` (or `OWLETLY_MIGRATE_STRICT=1`, also for `owletly-core --migrate`) refuses to apply anything while one is `modified` (a `missing` file, applied by a newer release, is left to the old-process check) (BUG-0094). The default stays warn-only |
| Concurrency | A Postgres advisory lock serialises concurrent runners; two deploys cannot interleave |
| Privileges | The runner connects as the database **owner** (dev: the compose superuser `owletly`). It creates `owletly_app` (`NOLOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE`) if missing and, after each module, grants it `USAGE` on the module schema, DML on its tables and `USAGE, SELECT` on its sequences (plus default privileges for future objects). `platform.audit_log` is append-only for `owletly_app`. In production the owner, `owletly_owner`, is **not** a superuser ([deploy](deploy.md) §3.5), so a migration may need nothing more than that: a function's `SET` clause may name a custom parameter only when `deploy/prod/postgres/init/10-roles.sh` grants `SET ON PARAMETER` on it (today `app.bypass_rls` only); set any other one with `set_config` in the function body (BUG-0132 review: `SET owletly.audit_prune` stopped core-migrate). `TestMigrationsApplyAsNonSuperuserOwner` (`internal/modules/all`) applies every migration as such an owner, with exactly the grants and extensions of 10-roles.sh |

## 2. Running them

```bash
cd services/core
go run ./cmd/owletly migrate up           # apply everything pending (dev, CI, one-off jobs)
go run ./cmd/owletly migrate up --strict  # the same, but refuse when an applied file changed on disk
go run ./cmd/owletly migrate status       # every file and its state (applied | pending | modified | missing)
go run ./cmd/owletly migrate verify       # exit 1 on checksum drift (modified or missing); pending is fine
```

Inspect state:

```sql
-- what has been applied, newest first
SELECT module, version, name, applied_at, duration_ms
FROM platform.schema_migrations ORDER BY applied_at DESC LIMIT 20;

-- highest version per module
SELECT module, max(version) FROM platform.schema_migrations GROUP BY module ORDER BY module;
```

`owletly-core` does **not** migrate on boot in production; migrations are a separate step (§6). In dev,
`make migrate` / `owletly migrate` is part of the startup recipe ([`local-dev.md`](local-dev.md) §5).

## 3. Writing a migration

1. Put the file in **your module's** migrations directory; never touch another module's schema (contract §4 rule 2).
2. Follow the conventions checklist in [`../architecture/data-model.md`](../architecture/data-model.md) §3 — in particular C3 (`tenant_id` first, RLS
   enrolment), C4 (tenant-leading unique/indexes), C6 (money columns), C8 (`text` + `CHECK` not `ENUM`), C13 (no FK
   across module schemas), C14 (no PII in cross-tenant tables).
3. Template for a new tenant table:

```sql
-- 0001_init.sql  (module: sales)
CREATE TABLE sales.orders (
  id          uuid PRIMARY KEY,                       -- UUIDv7 generated in Go
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id),
  number      text NOT NULL,
  status      text NOT NULL CHECK (status IN ('draft','pending_verification','voice_confirming',
              'advance_required','ready_for_dispatch','dispatched','delivered','refused','returned','cancelled')),
  total_minor bigint NOT NULL CHECK (total_minor >= 0),
  currency    char(3) NOT NULL DEFAULT 'BDT',
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, number)
);
CREATE INDEX orders_tenant_created_idx ON sales.orders (tenant_id, created_at DESC);
CREATE TRIGGER orders_touch BEFORE UPDATE ON sales.orders
  FOR EACH ROW EXECUTE FUNCTION platform.touch_updated_at();
SELECT platform.enable_tenant_rls('sales.orders');      -- ENABLE + FORCE RLS + policy tenant_isolation
COMMENT ON TABLE sales.orders IS 'Customer orders; lifecycle in contract §7';
```

4. Update your section of [`data-model.md`](../architecture/data-model.md) §4 (mark the table *implemented*, name the file) and your module doc.
5. **Never edit a file that has been applied anywhere** (including a teammate's database or CI cache that has
   merged to the shared branch). Add `NNNN+1_fix_….sql` instead.
6. Cross-tenant (network) tables are the only exception to RLS enrolment; they must be allow-listed in the RLS
   coverage test and hold no raw PII (D-049).

## 4. Safe-change patterns

Zero-downtime deploys require every migration to be **backward compatible with the previous release of the code**
(api and worker roll independently, overview.md §7.2). Use **expand → migrate → contract** across at least two releases.

| Change | Safe way |
|---|---|
| Add a column | `ADD COLUMN … NULL` (or with a constant default; fast in PG 17). Deploy code that writes it. Backfill in batches (a job, not the migration). Add `NOT NULL` later via `CHECK (col IS NOT NULL) NOT VALID` → `VALIDATE CONSTRAINT` → `SET NOT NULL` |
| Rename / change type | Add the new column, dual-write, backfill, switch reads, stop writing the old column, drop it in a later release |
| Drop a column/table | Only after no code in any deployed release reads it; ship the code change first |
| Add an index on a big table | `CREATE INDEX CONCURRENTLY` **cannot run** inside the one-transaction-per-file runner. Create the index in the migration that creates the table (empty), or use a documented manual step approved by Platform for existing large tables. Do not add escape hatches to the runner without an ADR |
| Add a foreign key / CHECK on a big table | `ADD CONSTRAINT … NOT VALID`, then `VALIDATE CONSTRAINT` in a later migration |
| Lock safety | Start migrations that touch hot tables with `SET LOCAL lock_timeout = '5s';` so a blocked `ALTER` fails fast instead of queueing every query behind it |
| Hot tables during live sales | `stock.stock_levels`, `closer.messages`: avoid long transactions; batch backfills (≤ 5 000 rows, sleep between) |
| Data fixes | Prefer a job or an ops action (audited, resumable). A data migration must be idempotent and bounded |
| Ledger (`books`) | No UPDATE/DELETE on journal lines ever, not even in a migration. Corrections are reversals (ADR-0008) |

## 5. Testing

* `testkit.NewDB(t, modules...)` creates an isolated throw-away database, runs the real migrations for the listed
  modules and returns a `*db.DB` whose runtime role is `owletly_app` — so RLS genuinely applies in tests.
* Required for every module with tables: a test that every table with a `tenant_id` column has `relrowsecurity` **and**
  `relforcerowsecurity` (the **RLS coverage test**), and a cross-tenant read test (tenant A cannot see B's rows,
  and a query without tenant context returns zero rows — BUG-0017).
* Run the migrations twice in a test to prove idempotency.
* Money and PII checks (planned lint): no `numeric(…,2)`, `real`, `double precision`, `money` columns; no `phone`
  columns outside the allow-list (data-model C6, C14).

RLS coverage query (run by hand when in doubt; expected exceptions are `platform.*` and the `shield.network_*` tables):

```sql
SELECT n.nspname AS schema, c.relname AS "table", c.relrowsecurity AS rls, c.relforcerowsecurity AS forced
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
JOIN pg_attribute a ON a.attrelid = c.oid AND a.attname = 'tenant_id' AND NOT a.attisdropped
WHERE c.relkind IN ('r','p') AND n.nspname NOT IN ('pg_catalog','information_schema')
  AND NOT (c.relrowsecurity AND c.relforcerowsecurity)
ORDER BY 1, 2;
```

## 6. Production deploy checklist

Run in order. A box left unchecked blocks the deploy.

- [ ] **Backup point.** A fresh PITR restore point / snapshot exists and its timestamp is noted in the release ticket (RPO ≤ 5 min).
- [ ] **Backward compatible.** The previous release of `api` and `worker` works against the post-migration schema
      (reviewed against §4; expand phase only).
- [ ] **Role model (BUG-0015).** The runtime pool logs in as `owletly_app_login` (or equivalent): neither superuser,
      `BYPASSRLS`, nor owner of any module table. Verify:
      ```sql
      SELECT rolname, rolsuper, rolbypassrls, rolcanlogin FROM pg_roles
      WHERE rolname IN ('owletly_owner','owletly_app','owletly_app_login');
      ```
      and, from an application session, `SELECT current_user, session_user;` — **both** must be the non-privileged role.
      Since 2026-12-07 owletly-core checks this itself at start with `OWLETLY_ENV=prod` and refuses to run otherwise
      (BUG-0015); `owletly db check-role` runs the same check by hand, `owletly db create-runtime-role` creates the role
      ([alpha runbook](alpha.md) §3).
- [ ] **Migrations run as a separate job** with the owner role (`owletly migrate`, owner URL in `OWLETLY_MIGRATE_DATABASE_URL`), before the rollout — never from the api/worker boot path.
- [ ] **Applied list reviewed.** `schema_migrations` shows exactly the expected new files; `owletly migrate verify` passes (none `modified` or `missing`).
- [ ] **RLS coverage query** (§5) returns only the allow-listed exceptions.
- [ ] **Smoke:** `GET /readyz` green on every replica; one tenant read and one write succeed; `GET /ops/v1/system` shows the new versions.
- [ ] **Rollback plan:** schema stays (forward-only). A release that **adds a migration cannot be rolled back** by
  redeploying the previous code: core's schema guard refuses a database holding migrations its binary does not embed, and
  `deploy.sh --rollback` refuses before changing anything ([deploy](deploy.md) §6.3, 2026-12-08). Plan to fix forward, or
  to restore the pre-deploy backup. State which.
- [ ] **KB:** data-model, module doc and changelog updated in the same release.

## 7. When something goes wrong

| Situation | What to do |
|---|---|
| Migration fails in CI/dev | The file's transaction rolled back; fix the SQL **in place** (it was never recorded as applied) and re-run |
| Migration failed in production | Same: nothing was recorded. Fix forward under the same number only if the file never applied anywhere; otherwise add a new file. Open an incident if it blocks a deploy (SEV3/SEV2) |
| `modified` checksum reported (`migrate verify` fails) | An applied file's text changed. Restore the original from Git; if the change is needed, put it in a new migration. Do **not** update the checksum row by hand. In dev, when the file was applied while still being edited (someone's `migrate up` ran it early), rebuild the dev database instead so the final text runs |
| Two branches both add `0007_…` in the same module | The later merge renumbers its file **before** it is applied anywhere shared |
| Lock timeout / long-running migration | Cancel the session (`pg_cancel_backend`), check for blocking transactions (`pg_stat_activity`), retry in a quiet window |
| Need to undo a data change | Write a forward migration or an ops action that reverses it; for the ledger use reversal entries |
| Dev database is a mess | Reset it ([`local-dev.md`](local-dev.md) §9) |
