-- connect 0052 (2026-12-08, money review of the alpha's phases 1-2): ops reads ACROSS workspaces of the two queues an
-- operator works from — open settlement reconciliation items (P2h, NEW-12) and owners' requests to dismiss a failed
-- import the channel may have paid out (P2n, NEW-33, D-1115). Ids, platform, reason, amounts and times only; never
-- the settlement report's free text. Numbered apart from connect's own sequence on purpose (parallel work;
-- forward-only, gaps allowed). EXECUTE for owletly_app is granted by the migration runner.

CREATE FUNCTION connect.recon_rows(p_status text, p_limit int)
RETURNS TABLE (id uuid, tenant_id uuid, connection_id uuid, platform text, import_id uuid, external_order_id text, reason text,
  gross_minor bigint, fee_minor bigint, refund_minor bigint, expected_minor bigint, currency text, status text, attempts int,
  created_at timestamptz, updated_at timestamptz)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT r.id, r.tenant_id, r.connection_id, c.platform, r.import_id, r.external_order_id, r.reason, r.gross_minor, r.fee_minor,
         r.refund_minor, r.expected_minor, r.currency::text, r.status, r.attempts, r.created_at, r.updated_at
    FROM connect.reconciliation_items r JOIN connect.connections c ON c.id = r.connection_id
   WHERE (p_status = '' OR r.status = p_status)
   ORDER BY r.created_at, r.id
   LIMIT greatest(1, least(p_limit, 500))
$$;
REVOKE ALL ON FUNCTION connect.recon_rows(text, int) FROM PUBLIC;

-- open dismissal requests: requested by the owner, not dismissed yet, the import still failed
CREATE FUNCTION connect.dismiss_request_rows(p_limit int)
RETURNS TABLE (link_id uuid, tenant_id uuid, connection_id uuid, platform text, external_order_id text, external_number text,
  platform_collected boolean, requested_at timestamptz, requested_by text, request_reason text)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT l.id, l.tenant_id, l.connection_id, c.platform, l.external_order_id, l.external_number, l.platform_collected,
         l.dismiss_requested_at, l.dismiss_requested_by, l.dismiss_request_reason
    FROM connect.order_links l JOIN connect.connections c ON c.id = l.connection_id
   WHERE l.dismiss_requested_at IS NOT NULL AND l.dismissed_at IS NULL AND l.state = 'failed'
   ORDER BY l.dismiss_requested_at, l.id
   LIMIT greatest(1, least(p_limit, 500))
$$;
REVOKE ALL ON FUNCTION connect.dismiss_request_rows(int) FROM PUBLIC;
