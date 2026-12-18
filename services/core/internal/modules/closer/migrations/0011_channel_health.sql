-- closer, 2026-12-12 (N-08): connected Meta inbox channels per workspace for the health check and the ops tenant page
-- (ids and counters only, D-932). closer.meta_health() counts the one-click assets (closer.meta_assets) only, so ops said
-- "No Facebook, Instagram or WhatsApp connected" for channels connected with a pasted token, by the demo seed or in the
-- simulator, which the console inbox lists from closer.channel_accounts (a one-click asset has its channel account too).
-- Forward-only.
CREATE FUNCTION closer.channel_health()
RETURNS TABLE (tenant_id uuid, channel text, accounts bigint, needs_attention bigint)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT a.tenant_id, a.channel, count(*), count(*) FILTER (WHERE a.status = 'needs_attention')
    FROM closer.channel_accounts a WHERE a.status <> 'disconnected'
   GROUP BY a.tenant_id, a.channel ORDER BY 1, 2 LIMIT 1500
$$;
REVOKE ALL ON FUNCTION closer.channel_health() FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA closer).
