-- owletly shield: fixes from the independent review (2026-11-22). 0002 is applied in shared
-- environments, so changes go here (never edit an applied migration).

-- ---------------------------------------------------------------------------------------------
-- Every wallet payment ever created for an advance attempt. The customer may open the payment page,
-- pick bKash, go back and pick Nagad: advance_payments only points at the latest choice, so a payment
-- completed on the earlier wallet must still be found (and pulled at expiry) — never dropped (§10).
-- ---------------------------------------------------------------------------------------------
CREATE TABLE shield.wallet_payments (
  id                  uuid PRIMARY KEY,
  tenant_id           uuid NOT NULL REFERENCES platform.tenants(id),
  advance_id          uuid NOT NULL REFERENCES shield.advance_payments(id),
  order_id            uuid NOT NULL,
  provider            text NOT NULL CHECK (provider IN ('bkash','nagad')),
  provider_payment_id text NOT NULL,
  amount_minor        bigint NOT NULL CHECK (amount_minor > 0),
  currency            char(3) NOT NULL,
  created_at          timestamptz NOT NULL,
  UNIQUE (tenant_id, provider, provider_payment_id)
);
CREATE INDEX wallet_payments_advance_idx ON shield.wallet_payments (tenant_id, advance_id);
SELECT platform.enable_tenant_rls('shield.wallet_payments');
COMMENT ON TABLE shield.wallet_payments IS 'Every wallet payment created for an advance attempt (wallet switches keep earlier payments findable).';

-- Refunds: a claim taken in a locked transaction before the wallet is called (one refund per
-- advance even on a double click), and the amount actually refunded (COD after a partial refund).
ALTER TABLE shield.advance_payments
  ADD COLUMN refund_started_at     timestamptz,
  ADD COLUMN refunded_amount_minor bigint CHECK (refunded_amount_minor IS NULL OR refunded_amount_minor > 0);

-- ---------------------------------------------------------------------------------------------
-- net_signals enforces the k-threshold floor itself (ADR-0010, fraud-scoring §3.1 "min_merchants
-- ≥ 2"): the SECURITY DEFINER function is the privacy boundary, so it must not trust its caller's
-- p_min_merchants (any code holding EXECUTE could otherwise read a single competitor's outcomes).
-- Same signature and result: CREATE OR REPLACE keeps owner and grants.
-- ---------------------------------------------------------------------------------------------
CREATE OR REPLACE FUNCTION shield.net_signals(
  p_phone_hmac text, p_pepper_version smallint, p_requester text, p_as_of timestamptz,
  p_half_life_days double precision, p_max_age_days int, p_min_merchants int, p_velocity_hours int,
  p_exclude_order_key text, p_participation boolean, p_blacklist_ttl_days int)
RETURNS TABLE (dnet_w double precision, rnet_w double precision, k_other int, suppressed boolean,
               v_other int, k_velocity int, b_total int, b_own int)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  WITH prm AS (
    SELECT greatest(2, p_min_merchants) AS mm         -- greatest() ignores NULL: NULL → 2
  ), o AS (
    SELECT n.contributor_hmac, n.outcome,
           power(0.5::float8, (greatest(0, extract(epoch FROM (p_as_of - n.occurred_at)))::float8 / 86400.0) / p_half_life_days) AS w
    FROM shield.network_outcomes n
    WHERE p_participation AND n.phone_hmac = p_phone_hmac AND n.pepper_version = p_pepper_version
      AND n.contributor_hmac <> p_requester
      AND n.occurred_at > p_as_of - make_interval(days => p_max_age_days)
  ), k AS (
    SELECT count(DISTINCT contributor_hmac)::int AS k FROM o
  ), vo AS (
    SELECT n.contributor_hmac FROM shield.network_orders n
    WHERE p_participation AND n.phone_hmac = p_phone_hmac AND n.pepper_version = p_pepper_version
      AND n.contributor_hmac <> p_requester AND n.order_key <> coalesce(p_exclude_order_key, '')
      AND n.placed_at > p_as_of - make_interval(hours => p_velocity_hours) AND n.placed_at <= p_as_of
  ), kv AS (
    SELECT count(DISTINCT contributor_hmac)::int AS k, count(*)::int AS n FROM vo
  ), bl AS (
    SELECT DISTINCT b.contributor_hmac FROM shield.network_blacklist b
    WHERE b.phone_hmac = p_phone_hmac AND b.pepper_version = p_pepper_version AND b.status = 'active' AND b.verified
      AND b.created_at > p_as_of - make_interval(days => p_blacklist_ttl_days) AND b.created_at <= p_as_of
      AND b.expires_at > p_as_of
      AND (b.contributor_hmac = p_requester OR (p_participation AND b.shared))
  )
  SELECT
    CASE WHEN k.k >= prm.mm THEN coalesce((SELECT sum(w) FROM o WHERE outcome = 'delivered'), 0) ELSE 0 END,
    CASE WHEN k.k >= prm.mm THEN coalesce((SELECT sum(w) FROM o WHERE outcome IN ('refused','returned')), 0) ELSE 0 END,
    CASE WHEN k.k >= prm.mm THEN k.k ELSE 0 END,
    (k.k > 0 AND k.k < prm.mm),
    CASE WHEN kv.k >= prm.mm THEN kv.n ELSE 0 END,
    CASE WHEN kv.k >= prm.mm THEN kv.k ELSE 0 END,
    (SELECT count(*)::int FROM bl),
    (SELECT count(*)::int FROM bl WHERE contributor_hmac = p_requester)
  FROM prm, k, kv
$$;
REVOKE ALL ON FUNCTION shield.net_signals(text, smallint, text, timestamptz, double precision, int, int, int, text, boolean, int) FROM PUBLIC;
