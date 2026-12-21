-- owletly billing 0074 (2026-12-12, BUG-0475): every tenant table references platform.tenants (convention C3,
-- data-model.md §3.1). 0002, 0003, 0006 and 0072 declared tenant_id without the foreign key. A workspace is archived,
-- never deleted (devprune and the alpha graduation delete its rows before the tenant), so no orphan is expected. Each
-- key is added NOT VALID (enforced at once for every new or changed row and for a tenant delete) and then validated in
-- its own sub-block, so a legacy orphan leaves that one key NOT VALID, with a warning, instead of failing the deploy.
-- The file runs in one transaction: writes to these tables and to platform.tenants wait for the scans (small tables).
-- Find such keys with
--   SELECT conrelid::regclass, conname FROM pg_constraint WHERE confrelid = 'platform.tenants'::regclass AND NOT convalidated;
-- Tables without tenant_id (invoice_sequences, fx_rates, fx_proposals, revenue_months, provider_tax_rates) are
-- platform-wide and unchanged. New billing tables declare tenant_id ... REFERENCES platform.tenants(id)
-- (TestTenantTablesReferenceTenants).
ALTER TABLE billing.subscriptions        ADD CONSTRAINT subscriptions_tenant_id_fkey        FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;
ALTER TABLE billing.invoices             ADD CONSTRAINT invoices_tenant_id_fkey             FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;
ALTER TABLE billing.dunning_events       ADD CONSTRAINT dunning_events_tenant_id_fkey       FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;
ALTER TABLE billing.notifications        ADD CONSTRAINT notifications_tenant_id_fkey        FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;
ALTER TABLE billing.webhook_events       ADD CONSTRAINT webhook_events_tenant_id_fkey       FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;
ALTER TABLE billing.credit_notes         ADD CONSTRAINT credit_notes_tenant_id_fkey         FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;
ALTER TABLE billing.tax_profiles         ADD CONSTRAINT tax_profiles_tenant_id_fkey         FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;
ALTER TABLE billing.subscription_items   ADD CONSTRAINT subscription_items_tenant_id_fkey   FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;
ALTER TABLE billing.payment_refunds      ADD CONSTRAINT payment_refunds_tenant_id_fkey      FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;
ALTER TABLE billing.workspace_tiers      ADD CONSTRAINT workspace_tiers_tenant_id_fkey      FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;
ALTER TABLE billing.token_buckets        ADD CONSTRAINT token_buckets_tenant_id_fkey        FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;
ALTER TABLE billing.token_ledger         ADD CONSTRAINT token_ledger_tenant_id_fkey         FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;
ALTER TABLE billing.token_reservations   ADD CONSTRAINT token_reservations_tenant_id_fkey   FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;
ALTER TABLE billing.token_grant_requests ADD CONSTRAINT token_grant_requests_tenant_id_fkey FOREIGN KEY (tenant_id) REFERENCES platform.tenants(id) NOT VALID;

DO $$
DECLARE
  t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['subscriptions', 'invoices', 'dunning_events', 'notifications', 'webhook_events', 'credit_notes',
                           'tax_profiles', 'subscription_items', 'payment_refunds', 'workspace_tiers', 'token_buckets',
                           'token_ledger', 'token_reservations', 'token_grant_requests'] LOOP
    BEGIN
      EXECUTE format('ALTER TABLE billing.%I VALIDATE CONSTRAINT %I', t, t || '_tenant_id_fkey');
    EXCEPTION WHEN foreign_key_violation THEN
      RAISE WARNING 'billing.%: rows of a tenant that no longer exists; %_tenant_id_fkey stays NOT VALID (BUG-0475)', t, t;
    END;
  END LOOP;
END $$;
