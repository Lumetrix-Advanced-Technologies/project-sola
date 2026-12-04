-- owletly ops 0003: ops.incident_meta is platform-only.
--
-- The runner grants owletly_app DML on every module schema, so without row-level
-- security any module code running inside db.InTenantTx could read or rewrite
-- every incident's draft flag, kill-switch link and target tenant. The table
-- has no tenant_id (incidents may be platform-wide), so platform.enable_tenant_rls
-- does not apply; this policy admits only platform transactions
-- (db.InPlatformTx / InPlatformReadTx set app.bypass_rls=on), which is how ops
-- reads and writes it. Foreign-key actions (incident delete, tenant delete)
-- are referential-integrity operations and are not subject to the policy.
ALTER TABLE ops.incident_meta ENABLE ROW LEVEL SECURITY;
ALTER TABLE ops.incident_meta FORCE ROW LEVEL SECURITY;
CREATE POLICY platform_only ON ops.incident_meta
  USING (current_setting('app.bypass_rls', true) = 'on')
  WITH CHECK (current_setting('app.bypass_rls', true) = 'on');
