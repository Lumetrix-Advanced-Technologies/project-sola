-- owletly checkout: Nagad is no longer a checkout method (founders, 2026-12-07: "Nagad only for our subscriptions").
-- The default payment_methods became [cod, bkash, card] (filtered by the country pack, which no longer offers Nagad);
-- a stored payment_methods that lists "nagad" (0004 added it on 2026-12-02) is cleaned in every checkout settings
-- layer. Idempotent; returns the number of layers changed (SELECT checkout.remove_nagad_method();).
CREATE FUNCTION checkout.remove_nagad_method() RETURNS int
LANGUAGE sql AS $$
  WITH upd AS (
    UPDATE platform.module_settings s
       SET data = jsonb_set(s.data, '{payment_methods}', CASE
             WHEN jsonb_array_length((s.data -> 'payment_methods') - 'nagad') = 0 THEN '["cod"]'::jsonb -- Nagad was the only choice
             ELSE (s.data -> 'payment_methods') - 'nagad' END),
           version = s.version + 1, updated_by = 'migration:checkout/0005_nagad_subscriptions_only', updated_at = now()
     WHERE s.module_id = 'checkout'
       AND jsonb_typeof(s.data -> 'payment_methods') = 'array'
       AND (s.data -> 'payment_methods') ? 'nagad'
    RETURNING 1)
  SELECT count(*)::int FROM upd
$$;
SELECT checkout.remove_nagad_method();
