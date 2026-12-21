-- owletly shield: Nagad is no longer offered to shoppers for advance fees (founders, 2026-12-07: "Nagad only for our
-- subscriptions"). New advance fees offer the payments providers of the country pack (bKash only in Bangladesh);
-- the deprecated wallet-kind settings drop it in every layer: wallet_providers_offered loses "nagad" (an emptied list
-- becomes ["bkash"]) and wallet_provider "nagad" becomes "bkash". Idempotent; returns the number of layers changed
-- (re-runnable: SELECT shield.remove_nagad_from_advances();).
CREATE FUNCTION shield.remove_nagad_from_advances() RETURNS int
LANGUAGE plpgsql AS $$
DECLARE a int; b int;
BEGIN
  UPDATE platform.module_settings s
     SET data = jsonb_set(s.data, '{wallet_providers_offered}',
                  CASE WHEN jsonb_array_length((s.data -> 'wallet_providers_offered') - 'nagad') = 0 THEN '["bkash"]'::jsonb
                       ELSE (s.data -> 'wallet_providers_offered') - 'nagad' END),
         version = s.version + 1, updated_by = 'migration:shield/0007_nagad_subscriptions_only', updated_at = now()
   WHERE s.module_id = 'shield'
     AND jsonb_typeof(s.data -> 'wallet_providers_offered') = 'array'
     AND (s.data -> 'wallet_providers_offered') ? 'nagad';
  GET DIAGNOSTICS a = ROW_COUNT;
  UPDATE platform.module_settings s
     SET data = jsonb_set(s.data, '{wallet_provider}', '"bkash"'::jsonb),
         version = s.version + 1, updated_by = 'migration:shield/0007_nagad_subscriptions_only', updated_at = now()
   WHERE s.module_id = 'shield' AND s.data ->> 'wallet_provider' = 'nagad';
  GET DIAGNOSTICS b = ROW_COUNT;
  RETURN a + b;
END $$;
SELECT shield.remove_nagad_from_advances();
