-- owletly connect, run 5 (2026-12-05 review fixes). Forward-only, additive.

-- 1. Consent binding (OAuth / key-grant callbacks). Start sets an HttpOnly cookie holding a nonce whose hash is kept
--    here; a callback that does not carry it does not create the connection: the grant is kept sealed on the state
--    (sealed_pending) and the signed-in person who started it confirms it (confirm_hash: the hash of a one-time token
--    sent to the browser that came back from the platform). WooCommerce posts its keys server-to-server: they are
--    kept pending until the browser returns (cookie) or the owner confirms.
ALTER TABLE connect.oauth_states
  ADD COLUMN bind_hash      text NOT NULL DEFAULT '' CHECK (bind_hash = '' OR bind_hash ~ '^[0-9a-f]{64}$'),
  ADD COLUMN confirm_hash   text NOT NULL DEFAULT '' CHECK (confirm_hash = '' OR confirm_hash ~ '^[0-9a-f]{64}$'),
  ADD COLUMN sealed_pending text NOT NULL DEFAULT '',
  ADD COLUMN pending_at     timestamptz,
  ADD COLUMN pending_account text NOT NULL DEFAULT '' CHECK (length(pending_account) <= 400);
CREATE INDEX oauth_states_confirm_idx ON connect.oauth_states (confirm_hash) WHERE confirm_hash <> '';

-- 2. Order links.
--    payment_ref        the books / sales reference of the channel's money: per connection from run 5
--                       ("<platform>:<connection tag>:<order id>"); links imported before keep the legacy
--                       "<platform>:<order id>" they were booked under (set below).
--    refund_recorded_at the channel refunded the buyer and connect booked it (before or after a payout).
--    status_sync_*      a known order's status sync failed; the order is pulled again until it succeeds.
--    fulfillment_*      owletly shipped a channel order and owes the channel the fulfillment: due until pushed,
--                       retried by the tick (paused / killed connections, channel outages).
--    pii_redacted_at    the marketplace retention policy removed the buyer's data (Amazon: 30 days after closing).
--    rts_*              a ready-to-ship request queued for the channel (Daraz), and why it failed.
ALTER TABLE connect.order_links
  ADD COLUMN payment_ref           text NOT NULL DEFAULT '' CHECK (length(payment_ref) <= 200),
  ADD COLUMN refund_recorded_at    timestamptz,
  ADD COLUMN status_sync_error     text NOT NULL DEFAULT '' CHECK (length(status_sync_error) <= 500),
  ADD COLUMN status_sync_failed_at timestamptz,
  ADD COLUMN fulfillment_due_at    timestamptz,
  ADD COLUMN fulfillment_retry_at  timestamptz,
  ADD COLUMN fulfillment_error     text NOT NULL DEFAULT '' CHECK (length(fulfillment_error) <= 500),
  ADD COLUMN pii_redacted_at       timestamptz,
  ADD COLUMN rts_requested_at      timestamptz,
  ADD COLUMN rts_error             text NOT NULL DEFAULT '' CHECK (length(rts_error) <= 500);
UPDATE connect.order_links l SET payment_ref = left(c.platform || ':' || l.external_order_id, 200)
  FROM connect.connections c WHERE c.id = l.connection_id AND l.order_id IS NOT NULL AND l.payment_ref = '';
CREATE INDEX order_links_resync_idx ON connect.order_links (tenant_id, connection_id, status_sync_failed_at)
  WHERE status_sync_error <> '';
CREATE INDEX order_links_fulfillment_due_idx ON connect.order_links (tenant_id, fulfillment_retry_at)
  WHERE fulfillment_due_at IS NOT NULL AND fulfillment_pushed_at IS NULL;

-- 3. Privacy webhooks reach a connection after it was disconnected: Shopify sends shop/redact 48 hours after the
--    app was uninstalled (owletly's own disconnect uninstalls it) and customers/redact up to months later. The
--    compliance topics (and app/uninstalled) route to the most recent connection of the account, disconnected
--    included; every other topic keeps route_account (live connections only).
CREATE FUNCTION connect.route_account_any(p_platform text, p_account text)
RETURNS TABLE (tenant_id uuid, connection_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT c.tenant_id, c.id FROM connect.connections c
   WHERE c.platform = p_platform AND c.external_account_id = p_account
   ORDER BY (c.status <> 'disconnected') DESC, c.connected_at DESC, c.id DESC
   LIMIT 1
$$;

-- 4. Ops: connections of every workspace (disconnected included), newest first, ids and states only.
CREATE FUNCTION connect.ops_connection_rows(p_platform text, p_status text, p_limit int)
RETURNS TABLE (tenant_id uuid, connection_id uuid, platform text, status text, mode text, display_name text,
               external_account_name text, connected_at timestamptz, disconnected_at timestamptz, last_error_code text,
               ops_killed boolean, failed_imports bigint)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT c.tenant_id, c.id, c.platform, c.status, c.mode, c.display_name, c.external_account_name, c.connected_at,
         c.disconnected_at, c.last_error_code, c.ops_killed,
         (SELECT count(*) FROM connect.order_links l WHERE l.connection_id = c.id AND l.state = 'failed')
    FROM connect.connections c
   WHERE (p_platform = '' OR c.platform = p_platform) AND (p_status = '' OR c.status = p_status)
   ORDER BY c.connected_at DESC, c.id DESC
   LIMIT greatest(1, least(p_limit, 500))
$$;

REVOKE ALL ON FUNCTION connect.route_account_any(text, text) FROM PUBLIC;
REVOKE ALL ON FUNCTION connect.ops_connection_rows(text, text, int) FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA connect).
