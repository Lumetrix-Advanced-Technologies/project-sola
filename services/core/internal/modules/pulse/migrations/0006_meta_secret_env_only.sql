-- owletly pulse 0006 (2026-12-22, D-1676 / CRED-2): Owletly's Meta app secret and verify token live in the server
-- environment only (OWLETLY_META_APP_SECRET, OWLETLY_META_VERIFY_TOKEN, with OWLETLY_META_APP_ID) and are read once at start
-- into the integrations hub. The pulse settings schema no longer has meta_app_secret and the module reads
-- none of them from a layer; this clears whatever any layer (global or workspace) still holds so no copy of a platform
-- credential stays in the database, and logs how many layers held one. A workspace layer that held its own Meta
-- app secret (an ads token of its own app) is cleared too: appsecret_proof is always Owletly's app's since D-1676. Idempotent: a second run touches nothing.
DO $$
DECLARE
  n int;
BEGIN
  WITH cleared AS (
    UPDATE platform.module_settings
       SET data = data - 'meta_app_secret',
           version = version + 1,
           updated_by = 'migration:pulse-0006',
           updated_at = now()
     WHERE module_id = 'pulse'
       AND data ?| ARRAY['meta_app_secret']
    RETURNING 1)
  SELECT count(*) INTO n FROM cleared;
  RAISE NOTICE 'pulse 0006: Meta app secrets cleared from % settings layer(s); OWLETLY_META_* in the server environment is the one source (D-1676)', n;
END $$;
