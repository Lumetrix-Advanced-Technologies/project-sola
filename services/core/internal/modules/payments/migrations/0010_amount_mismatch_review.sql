-- owletly payments 0010 (2026-12-19, BUG-1006): an open attempt whose provider record says money was taken and kept
-- (a paid status other than refunded in full) for another amount or currency, or without its amount, is held for review
-- once: the service sets its failure_code to 'amount_mismatch' (and its last_synced_at) in the transaction that refused
-- the record, nothing is applied or dropped, and it stays open so a matching record (a webhook, the merchant's sync,
-- ops' payments.reconcile_provider) still applies and ends the hold; so do a full refund at the provider and ops'
-- payments.resolve_review, which close it as failed. A disagreeing record that took no money (unpaid, or a Stripe
-- session with nothing to charge) holds nothing: the attempt expires as usual. Before, the refusal rolled back and the
-- expire and reconcile jobs pulled the same attempt on every run (on bKash, Nagad and SSLCommerz the expire job failed
-- for the tenant every minute) and health counted it as overdue for ever.
--
-- due_tenants: the 'expire' and 'reconcile' kinds skip attempts held for review (the service's dueOpenAttempts and
-- staleOpenAttempts do the same). health_counts: overdue_attempts no longer counts them; review_attempts does (payments
-- health is degraded while it is above 0). The other kinds and counts are unchanged from 0002_core.
CREATE OR REPLACE FUNCTION payments.due_tenants(p_kind text, p_now timestamptz, p_cutoff timestamptz, p_limit int)
RETURNS TABLE (tenant_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT DISTINCT t.tenant_id FROM (
    SELECT a.tenant_id FROM payments.attempts a
     WHERE p_kind = 'expire' AND a.status IN ('created','requires_action','authorised') AND a.expires_at <= p_now
       AND coalesce(a.failure_code, '') <> 'amount_mismatch'
    UNION ALL
    SELECT a.tenant_id FROM payments.attempts a
     WHERE p_kind = 'reconcile' AND a.status IN ('created','requires_action','authorised')
       AND a.created_at <= p_cutoff AND coalesce(a.last_synced_at, a.created_at) <= p_cutoff
       AND coalesce(a.failure_code, '') <> 'amount_mismatch'
    UNION ALL
    SELECT r.tenant_id FROM payments.refunds r
     WHERE p_kind = 'reconcile' AND r.status = 'pending' AND r.updated_at <= p_cutoff
    UNION ALL
    SELECT p.tenant_id FROM payments.provider_accounts p
     WHERE p_kind = 'connect' AND p.provider = 'stripe' AND p.external_account_id IS NOT NULL AND p.status <> 'disabled'
    UNION ALL
    SELECT p.tenant_id FROM payments.provider_accounts p
     WHERE p_kind = 'settlements' AND p.status = 'active'
  ) t
  LIMIT greatest(1, least(p_limit, 5000))
$$;

-- a new result column: the function is replaced, not altered
DROP FUNCTION payments.health_counts(timestamptz);
CREATE FUNCTION payments.health_counts(p_now timestamptz)
RETURNS TABLE (open_attempts bigint, overdue_attempts bigint, review_attempts bigint, pending_refunds bigint,
               failed_webhooks bigint, open_disputes bigint)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT (SELECT count(*) FROM payments.attempts WHERE status IN ('created','requires_action','authorised')),
         (SELECT count(*) FROM payments.attempts WHERE status IN ('created','requires_action','authorised')
            AND expires_at < p_now - interval '15 minutes' AND coalesce(failure_code, '') <> 'amount_mismatch'),
         (SELECT count(*) FROM payments.attempts WHERE status IN ('created','requires_action','authorised')
            AND failure_code = 'amount_mismatch'),
         (SELECT count(*) FROM payments.refunds WHERE status = 'pending'),
         (SELECT count(*) FROM payments.webhook_events WHERE status = 'failed'),
         (SELECT count(*) FROM payments.disputes WHERE status = 'open')
$$;

REVOKE ALL ON FUNCTION payments.health_counts(timestamptz) FROM PUBLIC;
-- EXECUTE for owletly_app is granted again by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA payments).
