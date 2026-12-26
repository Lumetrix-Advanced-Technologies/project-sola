-- owletly payments 0012 (2026-12-22, D-1676 / CRED-2): the Lumetrix Stripe account's keys live in the server environment
-- only (OWLETLY_STRIPE_SECRET_KEY, _PUBLISHABLE_KEY, _CONNECT_WEBHOOK_SECRET; the mode follows the key) and are read once
-- at start into the integrations hub. The settings schema no longer has stripe.secret_key, publishable_key,
-- connect_webhook_secret or mode, and the module reads none of them; this clears whatever a layer still holds (a vault-sealed
-- value or plaintext written through the ops settings editor) so no copy of a platform credential stays in the database,
-- and logs how many layers held one. stripe.api_version, base_url and connect_client_id are not credentials and stay.
-- Idempotent: a second run touches nothing.
DO $$
DECLARE
  n int;
BEGIN
  WITH cleared AS (
    UPDATE platform.module_settings
       SET data = jsonb_set(data, '{stripe}', (data -> 'stripe') - 'secret_key' - 'publishable_key' - 'connect_webhook_secret' - 'mode'),
           version = version + 1,
           updated_by = 'migration:payments-0012',
           updated_at = now()
     WHERE module_id = 'payments'
       AND jsonb_typeof(data -> 'stripe') = 'object'
       AND (data -> 'stripe') ?| ARRAY['secret_key', 'publishable_key', 'connect_webhook_secret', 'mode']
    RETURNING 1)
  SELECT count(*) INTO n FROM cleared;
  RAISE NOTICE 'payments 0012: platform Stripe keys cleared from % settings layer(s); OWLETLY_STRIPE_* in the server environment is the one source (D-1676)', n;
END $$;
