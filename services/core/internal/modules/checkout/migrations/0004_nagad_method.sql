-- owletly checkout: Nagad is a first-class Bangladesh checkout method (founders' decision 2026-12-02): the default
-- payment_methods became [cod, bkash, nagad, card] (filtered by the country pack). A Bangladeshi workspace that set
-- its own payment_methods and offers bKash gets nagad added (it was only a legacy advance choice before); one that
-- does not offer bKash keeps its choice. Idempotent; returns the number of workspaces changed.
CREATE FUNCTION checkout.backfill_nagad_method() RETURNS int
LANGUAGE sql AS $$
  WITH upd AS (
    UPDATE platform.module_settings s
       SET data = jsonb_set(s.data, '{payment_methods}', (s.data -> 'payment_methods') || '["nagad"]'::jsonb),
           version = s.version + 1, updated_by = 'migration:checkout/0004_nagad_method', updated_at = now()
      FROM platform.tenants t
     WHERE s.module_id = 'checkout' AND s.tenant_id = t.id AND upper(t.country) = 'BD'
       AND jsonb_typeof(s.data -> 'payment_methods') = 'array'
       AND (s.data -> 'payment_methods') ? 'bkash'
       AND NOT ((s.data -> 'payment_methods') ? 'nagad')
    RETURNING 1)
  SELECT count(*)::int FROM upd
$$;
SELECT checkout.backfill_nagad_method();
