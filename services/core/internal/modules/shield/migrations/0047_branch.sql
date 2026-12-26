-- shield 0047 (2026-12-26, public beta B2 follow-up; BUG-1460): the order's branch on shield's own rows, so the
-- assessment, verification, voice-call and advance-payment lists narrow to a branch-scoped caller's branches
-- (httpx.BranchScope) like sales' orders do. Forward-only; numbered after 0046.
--
-- branch_id is denormalised from the order (contracts.OrderSnapshot.BranchID, no FK across schemas, D-048), written
-- with every new assessment and verification; voice calls and advance payments take their verification's. A row
-- written before this migration has none (NULL): the hourly shield.network_provenance pass labels it from the order
-- through sales' contracts.Orders port (shield reads no other module's schema). Until then, and for an assessment of
-- no order (a "port" check before one exists), a branch-scoped caller does not see the row: a missing branch fails
-- closed. Unscoped callers (owners, admins, viewers without branches) see every row as before.
ALTER TABLE shield.assessments ADD COLUMN branch_id uuid;
ALTER TABLE shield.verifications ADD COLUMN branch_id uuid;
COMMENT ON COLUMN shield.assessments.branch_id IS
  'The order''s branch (sales.orders.branch_id, no FK; BUG-1460): NULL until labelled, or for an assessment of no order';
COMMENT ON COLUMN shield.verifications.branch_id IS 'The order''s branch (sales.orders.branch_id, no FK; BUG-1460): NULL until labelled';
CREATE INDEX assessments_branch_idx ON shield.assessments (tenant_id, branch_id, created_at DESC);
CREATE INDEX verifications_branch_idx ON shield.verifications (tenant_id, branch_id, updated_at DESC);

-- Workspaces holding rows of an order still without a branch (the labelling pass's work list). Tenant ids only.
CREATE FUNCTION shield.branch_due()
RETURNS TABLE (tenant_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT v.tenant_id FROM shield.verifications v WHERE v.branch_id IS NULL
  UNION
  SELECT a.tenant_id FROM shield.assessments a WHERE a.branch_id IS NULL AND a.trigger <> 'port'
  ORDER BY 1
$$;
REVOKE ALL ON FUNCTION shield.branch_due() FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA shield).
