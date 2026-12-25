-- owletly ops 0007 (2026-12-25, beta D5; D-746, D-1685, D-1693): the ledger of training-data exports. Forward-only.
--
-- One row per de-identified export an operator made (POST /ops/v1/training/exports): who, why, the period, the
-- manifest (counts per kind, versions, the pepper's fingerprint, the SHA-256 of the data) and the workspaces whose
-- records it holds. The data itself is never stored: the operator receives it once. tenant_ids lets a later opt-out
-- or erasure find every export that held a workspace's records; the export's own pseudonyms cannot be traced back
-- without the pepper. The rate limit counts these rows (training_export.go), one per attempt that got past the input
-- checks: the row is written ('running') before the records are read, so an export refused as too large or one that
-- failed counts too and the full scan cannot be repeated without bound; it ends 'exported' (with the data's SHA-256),
-- 'too_large' or 'failed'. Platform-only like ops.incident_meta (0003): no tenant_id column of its own, read and
-- written only inside platform transactions.
CREATE TABLE ops.training_exports (
  id           uuid PRIMARY KEY,
  actor        text        NOT NULL CHECK (length(actor) BETWEEN 1 AND 300),
  reason       text        NOT NULL CHECK (length(reason) BETWEEN 1 AND 500),
  since        timestamptz NOT NULL,
  until        timestamptz NOT NULL CHECK (until > since),
  records      int         NOT NULL CHECK (records >= 0),
  outcome      text        NOT NULL CHECK (outcome IN ('running','exported','too_large','failed')),
  sha256       text        NOT NULL DEFAULT '',
  manifest     jsonb       NOT NULL CHECK (jsonb_typeof(manifest) = 'object'),
  tenant_ids   uuid[]      NOT NULL DEFAULT '{}',
  created_at   timestamptz NOT NULL,
  CHECK (CASE WHEN outcome = 'exported' THEN sha256 ~ '^[0-9a-f]{64}$' ELSE sha256 = '' END)
);
CREATE INDEX training_exports_created_idx ON ops.training_exports (created_at DESC);
CREATE INDEX training_exports_tenants_idx ON ops.training_exports USING gin (tenant_ids);
ALTER TABLE ops.training_exports ENABLE ROW LEVEL SECURITY;
ALTER TABLE ops.training_exports FORCE ROW LEVEL SECURITY;
CREATE POLICY platform_only ON ops.training_exports
  USING (current_setting('app.bypass_rls', true) = 'on')
  WITH CHECK (current_setting('app.bypass_rls', true) = 'on');
