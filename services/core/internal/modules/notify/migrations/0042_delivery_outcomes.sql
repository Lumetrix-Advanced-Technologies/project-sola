-- notify 0042 (2026-12-08, reliability review of the alpha's phases 1-2): delivery outcomes for the monitoring stack,
-- read from the database instead of a process counter. notify_messages_total lives in the process that sends — the
-- worker after the live split, which serves no /metrics — and a bounce arrives later through the bounce reader, which
-- only ever counted notify_bounces_total: the NotifyDeliveryFailing alert went blind exactly when it matters. The
-- postgres exporter (deploy/prod/monitoring/postgres-exporter/queries.yml, role owletly_monitor, EXECUTE granted by
-- deploy/prod/postgres/grants.sh) reads aggregate counts only: channel, outcome, how many — never a recipient, a body or
-- a workspace. Numbered apart from notify's own sequence on purpose (parallel work; forward-only, gaps allowed).
--
--   failed | bounced | complained   messages that ended that way within p_since (by their last update)
--   stuck                           messages still queued or sending 15 minutes after they were due (the delivery job
--                                   or the transport is not moving them)
CREATE FUNCTION notify.delivery_outcomes(p_since interval)
RETURNS TABLE (channel text, status text, messages bigint)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT m.channel, m.status, count(*)
    FROM notify.messages m
   WHERE m.status IN ('failed', 'bounced', 'complained')
     AND m.updated_at > now() - least(greatest(p_since, interval '1 minute'), interval '7 days')
   GROUP BY m.channel, m.status
  UNION ALL
  SELECT m.channel, 'stuck', count(*)
    FROM notify.messages m
   WHERE m.status IN ('queued', 'sending')
     AND coalesce(m.not_before, m.created_at) < now() - interval '15 minutes'
   GROUP BY m.channel
$$;
REVOKE ALL ON FUNCTION notify.delivery_outcomes(interval) FROM PUBLIC;
