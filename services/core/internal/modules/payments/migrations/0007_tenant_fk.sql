-- owletly payments 0007 (2026-12-12, BUG-0475): every tenant table references platform.tenants (convention C3,
-- data-model.md §3.1). 0002 declared tenant_id without the foreign key. A workspace is archived, never deleted (devprune
-- and the alpha graduation delete its rows before the tenant), so no orphan is expected. Each key is added NOT VALID
-- (enforced at once for every new or changed row and for a tenant delete) and then validated in its own sub-block, so a
-- legacy orphan leaves that one key NOT VALID, with a warning, instead of failing the deploy. The file runs in one
-- transaction: writes to these tables and to platform.tenants wait for the scans (small tables). Find such keys with
--   SELECT conrelid::regclass, conname FROM pg_constraint WHERE confrelid = 'platform.tenants'::regclass AND NOT convalidated;
-- New payments tables declare tenant_id ... REFERENCES platform.tenants(id) (TestTenantTablesReferenceTenants).
ALTER TABLE payments.provider_accounts ADD CONSTRAINT provider_accounts_tenant_id_fkey FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;
ALTER TABLE payments.attempts          ADD CONSTRAINT attempts_tenant_id_fkey          FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;
ALTER TABLE payments.refunds           ADD CONSTRAINT refunds_tenant_id_fkey           FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;
ALTER TABLE payments.webhook_events    ADD CONSTRAINT webhook_events_tenant_id_fkey    FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;
ALTER TABLE payments.settlements       ADD CONSTRAINT settlements_tenant_id_fkey       FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;
ALTER TABLE payments.settlement_lines  ADD CONSTRAINT settlement_lines_tenant_id_fkey  FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;
ALTER TABLE payments.disputes          ADD CONSTRAINT disputes_tenant_id_fkey          FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;

DO $$
DECLARE
  t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['provider_accounts', 'attempts', 'refunds', 'webhook_events', 'settlements', 'settlement_lines', 'disputes'] LOOP
    BEGIN
      EXECUTE format('ALTER TABLE payments.%I VALIDATE CONSTRAINT %I', t, t || '_tenant_id_fkey');
    EXCEPTION WHEN foreign_key_violation THEN
      RAISE WARNING 'payments.%: rows of a tenant that no longer exists; %_tenant_id_fkey stays NOT VALID (BUG-0475)', t, t;
    END;
  END LOOP;
END $$;
