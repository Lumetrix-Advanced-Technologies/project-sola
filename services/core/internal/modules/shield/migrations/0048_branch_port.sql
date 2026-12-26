-- shield 0048 (2026-12-26, public beta B2 follow-up; BUG-1460 review): a "port" assessment is labelled with its
-- order's branch too. Forward-only; numbered after 0047.
--
-- 0047's work list skipped assessments with trigger 'port' as if they had no order, but the only persisted port
-- assessment (contracts.Risk.Assess) requires its order_id; the what-if paths (Simulate, CustomerRisk) persist
-- nothing. Such a row was hidden from every branch-scoped caller for good. The labelling pass (branch.go) now reads
-- the order of every unlabelled assessment; an order sales does not hold stays unlabelled (fails closed) as before.
CREATE OR REPLACE FUNCTION shield.branch_due()
RETURNS TABLE (tenant_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT v.tenant_id FROM shield.verifications v WHERE v.branch_id IS NULL
  UNION
  SELECT a.tenant_id FROM shield.assessments a WHERE a.branch_id IS NULL
  ORDER BY 1
$$;
REVOKE ALL ON FUNCTION shield.branch_due() FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA shield).
COMMENT ON COLUMN shield.assessments.branch_id IS
  'The order''s branch (sales.orders.branch_id, no FK; BUG-1460): NULL until labelled, or while sales does not hold the order';
