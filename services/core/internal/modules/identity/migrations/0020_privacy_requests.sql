-- identity 0020: privacy requests (E7, 2026-12-23; security.md §6.7, kb/runbooks/privacy.md). Forward-only.
-- Numbered 0020 on purpose: the beta's identity work (email verification, password reset, the owner two-step policy)
-- continues the 0007+ sequence in parallel; the runner applies files per version, gaps included.
--
-- workspace_exports: "Export my workspace" (an owner's archive of every module's rows, one a day, kept 24 hours as a
-- Postgres large object so core-api can stream what core-worker wrote). A tenant table: RLS, purged with the workspace.
--
-- workspace_closures: "Close workspace" (30-day scheduled deletion with email confirmation). The column is workspace_id,
-- NOT tenant_id, on purpose: the row must outlive the purge (operators see what was deleted and when), and the purge
-- deletes every row of every table that has a tenant_id column (devprune). Only identity reads it, in platform
-- transactions; one row per workspace (a later request after a cancellation reuses it; the audit log keeps history).

CREATE TABLE identity.workspace_exports (
  id            uuid PRIMARY KEY,
  tenant_id     uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  requested_by  uuid NOT NULL, -- identity.users.id (no FK: the account may go before the export expires)
  status        text NOT NULL CHECK (status IN ('pending', 'running', 'ready', 'failed', 'expired')),
  requested_at  timestamptz NOT NULL,
  started_at    timestamptz,
  finished_at   timestamptz,
  expires_at    timestamptz,       -- the signed link stops working here (finished + 24 h)
  archive_oid   oid,               -- pg_largeobject; unlinked when the export expires or the workspace is purged
  size_bytes    bigint NOT NULL DEFAULT 0,
  row_count     bigint NOT NULL DEFAULT 0,
  modules       jsonb NOT NULL DEFAULT '[]'::jsonb, -- module ids in the archive
  error         text NOT NULL DEFAULT '',
  updated_at    timestamptz NOT NULL
);
CREATE INDEX workspace_exports_tenant_idx ON identity.workspace_exports (tenant_id, requested_at DESC);
CREATE INDEX workspace_exports_expiry_idx ON identity.workspace_exports (expires_at) WHERE status = 'ready';
SELECT platform.enable_tenant_rls('identity.workspace_exports');
COMMENT ON TABLE identity.workspace_exports IS 'Owner-requested workspace exports (E7): one a day, a 24-hour signed link, the archive in a large object';

CREATE TABLE identity.workspace_closures (
  workspace_id        uuid PRIMARY KEY, -- platform.tenants.id; no FK and not named tenant_id: the row outlives the purge
  slug                text NOT NULL,    -- as it was when requested (the tenant row is anonymised afterwards)
  requested_by        uuid NOT NULL,    -- identity.users.id
  requested_at        timestamptz NOT NULL,
  reason              text NOT NULL DEFAULT '',
  confirm_digest      text NOT NULL DEFAULT '', -- sha256 of the emailed confirmation token; '' once used
  confirm_expires_at  timestamptz,
  confirmed_at        timestamptz,
  scheduled_for       timestamptz,     -- confirmed_at + 30 days
  cancelled_at        timestamptz,
  cancelled_by        text NOT NULL DEFAULT '', -- 'owner' or the operator (audit actor string)
  cancel_reason       text NOT NULL DEFAULT '',
  started_at          timestamptz,     -- the purge began (access closed)
  executed_at         timestamptz,     -- the purge finished
  status              text NOT NULL CHECK (status IN ('pending_confirmation', 'scheduled', 'purging', 'done', 'cancelled')),
  rows_deleted        bigint NOT NULL DEFAULT 0,
  kept                jsonb NOT NULL DEFAULT '[]'::jsonb, -- tables kept for the statutory period (security.md §6.3)
  error               text NOT NULL DEFAULT '',           -- why the purge waits (operators act on it)
  created_at          timestamptz NOT NULL,
  updated_at          timestamptz NOT NULL
);
CREATE INDEX workspace_closures_status_idx ON identity.workspace_closures (status, scheduled_for);
COMMENT ON TABLE identity.workspace_closures IS 'Owner-requested workspace closures (E7): email confirmation, 30 days, then the purge on the owner connection keeping billing and tax records';
