-- shield 0041 (2026-12-07, founders' P3-13 clean-up 2, D-1098): the old wallet code (advance fees of rail 'wallet',
-- frozen since D-537) may be removed only after bKash's 60-day refund window has passed for every advance paid on
-- it. This reports the newest paid wallet advance across workspaces (ids and dates only), so health and the go-live
-- checklist can show the date from which the removal is safe. Numbered apart from shield's own sequence on purpose
-- (another engineer builds shield in parallel; forward-only, gaps allowed).
CREATE FUNCTION shield.legacy_wallet_last_paid()
RETURNS TABLE (last_paid_at timestamptz, paid_count bigint)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT max(coalesce(a.paid_at, a.updated_at)), count(*)
    FROM shield.advance_payments a
   WHERE a.rail = 'wallet' AND a.status IN ('paid', 'refunded')
$$;
REVOKE ALL ON FUNCTION shield.legacy_wallet_last_paid() FROM PUBLIC;
