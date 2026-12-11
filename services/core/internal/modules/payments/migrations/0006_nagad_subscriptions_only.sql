-- owletly payments: Nagad is no longer a shopper rail (founders, 2026-12-07: "Nagad only for our subscriptions";
-- it collects Owletly's own invoices in billing). The Bangladesh country pack stopped offering it to checkout, so a
-- stored providers_enabled that still lists it is cleaned: "nagad" is removed from every payments settings layer
-- (workspace and global). The merchant's Nagad credentials stay stored (unused) and a pending Nagad attempt or
-- manual refund still finishes. Applied migrations are never edited (0004 made Nagad first-class on 2026-12-02).
-- Idempotent; returns the number of layers changed (re-runnable: SELECT payments.remove_nagad_from_checkout();).
CREATE FUNCTION payments.remove_nagad_from_checkout() RETURNS int
LANGUAGE sql AS $$
  WITH upd AS (
    UPDATE platform.module_settings s
       SET data = jsonb_set(s.data, '{providers_enabled}', (s.data -> 'providers_enabled') - 'nagad'),
           version = s.version + 1, updated_by = 'migration:payments/0006_nagad_subscriptions_only', updated_at = now()
     WHERE s.module_id = 'payments'
       AND jsonb_typeof(s.data -> 'providers_enabled') = 'array'
       AND (s.data -> 'providers_enabled') ? 'nagad'
    RETURNING 1)
  SELECT count(*)::int FROM upd
$$;
SELECT payments.remove_nagad_from_checkout();
