-- owletly payments: Nagad is a first-class Bangladesh provider (founders' decision 2026-12-02, superseding "off by
-- default" of 0003). Applied migrations are never edited.
--
-- 1. Manual refunds: a provider without a refund API (Nagad) gets PENDING refunds with origin 'manual' — the merchant
--    refunds in the provider's merchant panel and confirms it in Owletly with the provider's reference (or cancels).
ALTER TABLE payments.refunds DROP CONSTRAINT refunds_origin_check;
ALTER TABLE payments.refunds ADD CONSTRAINT refunds_origin_check CHECK (origin IN ('owletly','provider','manual'));
CREATE INDEX refunds_manual_pending_idx ON payments.refunds (tenant_id, created_at) WHERE origin = 'manual' AND status = 'pending';

-- 2. Backfill: providers_enabled now defaults to the country pack (Bangladesh: bkash + nagad) while unset. A
--    Bangladeshi workspace whose explicit list enables bKash (e.g. the demo workspace, enabled by `owletly seed`) gets
--    Nagad added; a workspace that disabled bKash, or every provider, keeps its choice. Idempotent; returns the
--    number of workspaces changed (re-runnable by an operator: SELECT payments.backfill_nagad_enabled();).
CREATE FUNCTION payments.backfill_nagad_enabled() RETURNS int
LANGUAGE sql AS $$
  WITH upd AS (
    UPDATE platform.module_settings s
       SET data = jsonb_set(s.data, '{providers_enabled}', (s.data -> 'providers_enabled') || '["nagad"]'::jsonb),
           version = s.version + 1, updated_by = 'migration:payments/0004_nagad_first_class', updated_at = now()
      FROM platform.tenants t
     WHERE s.module_id = 'payments' AND s.tenant_id = t.id AND upper(t.country) = 'BD'
       AND jsonb_typeof(s.data -> 'providers_enabled') = 'array'
       AND (s.data -> 'providers_enabled') ? 'bkash'
       AND NOT ((s.data -> 'providers_enabled') ? 'nagad')
    RETURNING 1)
  SELECT count(*)::int FROM upd
$$;
SELECT payments.backfill_nagad_enabled();
