-- owletly closer: webhook routing statistics for Health (closer.channel_routes has no policies; SECURITY DEFINER access only).
CREATE FUNCTION closer.route_stats()
RETURNS TABLE (channel text, active_routes bigint)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT r.channel, count(*) FILTER (WHERE r.active) FROM closer.channel_routes r GROUP BY r.channel ORDER BY r.channel
$$;
REVOKE ALL ON FUNCTION closer.route_stats() FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA closer).
