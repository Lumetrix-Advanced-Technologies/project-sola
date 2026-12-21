-- One-time secrets are never kept for an idempotent replay (httpx.NoReplay, 2026-12-05 review): a stored response
-- that carried an API-key secret, a webhook signing secret, a session token or a temporary password is reduced to
-- "this request ran" — its body is dropped (it sat in plaintext here for up to 24 h) and a repeat with the same
-- Idempotency-Key now answers 409 idempotent_secret_not_replayable instead of the secret, without running twice.
UPDATE platform.idempotency_keys
   SET response_body = NULL, response_headers = '{"!no-replay": "secret"}'::jsonb
 WHERE response_body IS NOT NULL
   AND (position(convert_to('"secret":"', 'UTF8') IN response_body) > 0
     OR position(convert_to('"access_token":"', 'UTF8') IN response_body) > 0
     OR position(convert_to('"temporary_password":"', 'UTF8') IN response_body) > 0);
