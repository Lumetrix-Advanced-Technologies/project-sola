-- shield 0043 (2026-12-19, BUG-1014): the workspaces holding an open (initiated) advance, ids only. When the operator
-- tightens the not-ready cap on the global settings layer (ops console: ops.setting.updated without a tenant), shield
-- re-checks the open advances of each of them (job shield.advance_recheck), not only the advances requested from then
-- on. Numbered after 0042 (shield's sequence has gaps on purpose; forward-only).
CREATE FUNCTION shield.open_advance_tenants()
RETURNS TABLE (tenant_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT DISTINCT a.tenant_id FROM shield.advance_payments a WHERE a.status = 'initiated' ORDER BY a.tenant_id
$$;
REVOKE ALL ON FUNCTION shield.open_advance_tenants() FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA shield).
