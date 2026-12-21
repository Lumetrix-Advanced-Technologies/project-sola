-- owletly connect, 2026-12-05 review (reliability and platform policies). Forward-only, additive.

-- 1. Compliance webhooks (Shopify customers/data_request, customers/redact, shop/redact) reach EVERY connection of the
--    account, disconnected ones included: owletly's own disconnect uninstalls the app, Shopify sends shop/redact 48
--    hours later and customers/redact up to months later, and the same shop may have been connected from more than one
--    workspace. Ids only; every other topic keeps route_account (live connections) and app/uninstalled
--    route_account_any (0010).
CREATE FUNCTION connect.route_account_all(p_platform text, p_account text)
RETURNS TABLE (tenant_id uuid, connection_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT c.tenant_id, c.id FROM connect.connections c
   WHERE c.platform = p_platform AND c.external_account_id = p_account
   ORDER BY (c.status <> 'disconnected') DESC, c.connected_at DESC, c.id DESC
   LIMIT 50
$$;

-- 2. Order links: closed_at is when the channel order reached a final status (delivered, cancelled, returned,
--    refunded). The marketplace buyer-data retention counts from it (Amazon SP-API Data Protection Policy: buyer data
--    at most 30 days after the order is delivered or cancelled; pii_redacted_at, 0010, records that it was removed).
ALTER TABLE connect.order_links ADD COLUMN closed_at timestamptz;
UPDATE connect.order_links SET closed_at = coalesce(last_synced_at, created_at)
 WHERE external_status IN ('delivered','cancelled','returned','refunded') AND closed_at IS NULL;
CREATE INDEX order_links_retention_idx ON connect.order_links (tenant_id, connection_id)
  WHERE order_id IS NOT NULL AND pii_redacted_at IS NULL;

-- 3. Sourcing orders: a confirmed order that could not be placed yet (connection paused or killed, platform switched
--    off, supplier outage past the job's retries) is placed again by the tick from place_retry_at (NULL = nothing to
--    retry: placed, or refused for good with its error).
ALTER TABLE connect.sourcing_orders ADD COLUMN place_retry_at timestamptz;
UPDATE connect.sourcing_orders SET place_retry_at = updated_at WHERE status = 'confirmed';
CREATE INDEX sourcing_orders_retry_idx ON connect.sourcing_orders (tenant_id, place_retry_at) WHERE status = 'confirmed';

-- 4. What the tick catches up on (ids only): fulfillments owed to a channel (order_links.fulfillment_due_at, 0010)
--    and sourcing orders to place, per live connection, once their retry time has come.
CREATE FUNCTION connect.catchup_due(p_now timestamptz, p_limit int)
RETURNS TABLE (tenant_id uuid, connection_id uuid, kind text)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  (SELECT l.tenant_id, l.connection_id, 'fulfillment'::text FROM connect.order_links l
     JOIN connect.connections c ON c.id = l.connection_id
    WHERE l.fulfillment_due_at IS NOT NULL AND l.fulfillment_pushed_at IS NULL AND l.fulfillment_retry_at <= p_now
      AND c.status = 'active' AND NOT c.ops_killed
    GROUP BY l.tenant_id, l.connection_id)
  UNION ALL
  (SELECT s.tenant_id, s.connection_id, 'sourcing'::text FROM connect.sourcing_orders s
     JOIN connect.connections c ON c.id = s.connection_id
    WHERE s.status = 'confirmed' AND s.place_retry_at <= p_now AND c.status = 'active' AND NOT c.ops_killed
    GROUP BY s.tenant_id, s.connection_id)
  LIMIT greatest(1, least(p_limit, 5000))
$$;

-- 5. Marketplace buyer-data retention: the connections of a platform (disconnected ones included: their orders keep
--    the buyer's data too) holding imported orders whose buyer data is due for removal.
CREATE FUNCTION connect.pii_retention_due(p_platform text, p_closed_before timestamptz, p_placed_before timestamptz, p_limit int)
RETURNS TABLE (tenant_id uuid, connection_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT c.tenant_id, c.id FROM connect.connections c
   WHERE c.platform = p_platform
     AND EXISTS (SELECT 1 FROM connect.order_links l WHERE l.connection_id = c.id AND l.order_id IS NOT NULL
                   AND l.pii_redacted_at IS NULL
                   AND (l.closed_at < p_closed_before OR coalesce(l.placed_at, l.created_at) < p_placed_before))
   ORDER BY c.id
   LIMIT greatest(1, least(p_limit, 5000))
$$;

REVOKE ALL ON FUNCTION connect.route_account_all(text, text) FROM PUBLIC;
REVOKE ALL ON FUNCTION connect.catchup_due(timestamptz, int) FROM PUBLIC;
REVOKE ALL ON FUNCTION connect.pii_retention_due(text, timestamptz, timestamptz, int) FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA connect).
