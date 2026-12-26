-- owletly connect 0053 (2026-12-22, D-1676 / CRED-2): Owletly's app at each platform (client id, client secret, webhook
-- secret, secret extras such as the Meta verify token) lives in the server environment only (OWLETLY_<PLATFORM>_*), read
-- once at start into the integrations hub. The action that sealed those values into this table (connect.set_app_credentials,
-- the pre-D-1676 development fallback reading OWLETLY_CONNECT_* variables) is gone; connect.set_app_extras keeps only the
-- public extras and the api_version override. This logs how many rows still held a client id or a sealed secret, then
-- drops the columns, so no copy of a platform credential (sealed or not) stays in the database. Forward-only: a row keeps
-- its extras and api_version.
DO $$
DECLARE
  n int;
BEGIN
  SELECT count(*) INTO n FROM connect.app_credentials
   WHERE client_id <> '' OR sealed_client_secret <> '' OR sealed_webhook_secret <> '' OR sealed_extra <> '' OR secret_envs <> '{}'::jsonb;
  RAISE NOTICE 'connect 0053: app ids and sealed app secrets dropped from % platform row(s); OWLETLY_<PLATFORM>_* in the server environment is the one source (D-1676)', n;
END $$;

ALTER TABLE connect.app_credentials
  DROP COLUMN client_id,
  DROP COLUMN sealed_client_secret,
  DROP COLUMN sealed_webhook_secret,
  DROP COLUMN client_secret_hint,
  DROP COLUMN sealed_extra,
  DROP COLUMN secret_envs;

COMMENT ON TABLE connect.app_credentials IS 'the public extras and api_version override of Owletly''s app at each platform (connect.set_app_extras); the app itself lives in the server environment (OWLETLY_<PLATFORM>_*, D-1676); global, operator-managed';
