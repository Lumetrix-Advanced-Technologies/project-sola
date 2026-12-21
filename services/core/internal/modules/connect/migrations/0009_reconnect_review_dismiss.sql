-- owletly connect, run 4 (2026-12-05): in-place reconnect, the Meta data-deletion review of catalog connections,
-- dismissed channel imports and the environment variables app secrets came from. Forward-only, additive.

-- 1. In-place reconnect (POST /v1/connect/connections/{id}/reconnect): the consent round trip remembers which
--    connection it renews; the callback then replaces that connection's sealed credentials (same platform account
--    only) instead of creating a new connection.
ALTER TABLE connect.oauth_states ADD COLUMN reconnect_connection_id uuid;
ALTER TABLE connect.connections ADD COLUMN reconnected_at timestamptz;

-- 2. Meta catalog connections and Meta data deletion requests: the Facebook user who granted a meta_catalog
--    connection is kept as an HMAC (closer's user hash, never the id); a data deletion request of that user flags the
--    connection for an operator's review (review_reason meta_data_deletion, review_ref = the request's confirmation
--    code). Ops disconnects it (or clears the flag) with connect.resolve_privacy_review.
ALTER TABLE connect.connections
  ADD COLUMN meta_user_hash text NOT NULL DEFAULT '' CHECK (meta_user_hash = '' OR meta_user_hash ~ '^[0-9a-f]{64}$'),
  ADD COLUMN review_reason  text NOT NULL DEFAULT '' CHECK (review_reason IN ('', 'meta_data_deletion')),
  ADD COLUMN review_ref     text NOT NULL DEFAULT '' CHECK (length(review_ref) <= 40),
  ADD COLUMN review_at      timestamptz;
CREATE INDEX connections_meta_user_idx ON connect.connections (meta_user_hash) WHERE meta_user_hash <> '';
CREATE INDEX connections_review_idx ON connect.connections (review_at DESC) WHERE review_reason <> '';

-- 3. A failed channel import the owner (or ops) gives up on is marked skipped with skip_reason 'dismissed', who and
--    why (audited). It leaves the failed list; the order is never imported (a later webhook does not revive it).
ALTER TABLE connect.order_links
  ADD COLUMN dismissed_by     text NOT NULL DEFAULT '' CHECK (length(dismissed_by) <= 200),
  ADD COLUMN dismissed_reason text NOT NULL DEFAULT '' CHECK (length(dismissed_reason) <= 300),
  ADD COLUMN dismissed_at     timestamptz;

-- 4. App credentials: the OWLETLY_CONNECT_* variable each secret was read from ({client_secret: NAME,
--    webhook_secret: NAME, "extra.<key>": NAME}) — names only, so ops can see where a secret came from and whether
--    the variable still holds it (GET /ops/v1/connect/app-credentials).
ALTER TABLE connect.app_credentials
  ADD COLUMN secret_envs jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(secret_envs) = 'object');

-- Flags every live meta_catalog connection of a Facebook user (by closer's user hash) for review; returns ids only.
CREATE FUNCTION connect.flag_meta_user(p_hash text, p_ref text, p_now timestamptz)
RETURNS TABLE (tenant_id uuid, connection_id uuid)
LANGUAGE sql VOLATILE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  UPDATE connect.connections c SET review_reason = 'meta_data_deletion', review_ref = left(p_ref, 40), review_at = p_now,
         updated_at = p_now
   WHERE c.meta_user_hash = p_hash AND p_hash ~ '^[0-9a-f]{64}$' AND c.platform = 'meta_catalog' AND c.status <> 'disconnected'
  RETURNING c.tenant_id, c.id
$$;

-- Connections waiting for an operator's privacy review (ids, platform, status and the request reference only).
CREATE FUNCTION connect.review_rows(p_ref text, p_limit int)
RETURNS TABLE (tenant_id uuid, connection_id uuid, platform text, status text, review_reason text, review_ref text,
               review_at timestamptz)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT c.tenant_id, c.id, c.platform, c.status, c.review_reason, c.review_ref, c.review_at FROM connect.connections c
   WHERE c.review_reason <> '' AND (p_ref = '' OR c.review_ref = p_ref)
   ORDER BY c.review_at DESC, c.id
   LIMIT greatest(1, least(p_limit, 500))
$$;

REVOKE ALL ON FUNCTION connect.flag_meta_user(text, text, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION connect.review_rows(text, int) FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA connect).
