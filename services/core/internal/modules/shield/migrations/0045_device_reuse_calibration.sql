-- shield 0045 (public beta, track D6; ADR-0031, fraud-scoring §3.8 and §9): the DEVICE_REUSE signal of srs-2.1 and the
-- calibration snapshots.
--
-- DEVICE_REUSE. Owletly's own checkout page keeps one random code per browser; checkout stores only its pseudonym
-- (contracts.DeviceHMAC) on the order's consent, and only under a notice version that names the device code. Where
-- shield.device_reuse is on, an assessment keeps that pseudonym (assessments.device_hmac, the merchant's own orders) and,
-- for an order that may reach the network (the provenance gate of 0008 and the notice of 0044, networkEligible), one
-- network row (network_devices: device, phone and contributor pseudonyms, the placement time; nothing else). The signal
-- counts the distinct other phone numbers the device placed orders with in the window: the merchant's own always, other
-- merchants' only from at least min_merchants distinct other merchants (the k-threshold of net_signals). Every device
-- pseudonym is forgotten 30 days after it was recorded (contracts.DeviceKeyRetention): the daily shield.purge_network
-- deletes the network rows (net_purge_devices) and blanks the assessments' column. Erasure of a phone or of a merchant's
-- contribution, and the provenance withdrawal, take the device rows too (the functions are replaced below with the same
-- signatures).
--
-- Calibration. The daily job shield.calibration_snapshot labels the cash-on-delivery orders that finished in the
-- trailing calibration window with the last assessment made before they finished and keeps, per workspace and day, the
-- sums the metrics are made of (Brier score, log loss, reliability bins, decision bands, model versions, a histogram of
-- p for ROC-AUC). Aggregates only: no order, phone or customer.
-- Numbered after 0044 (shield's sequence has gaps on purpose; forward-only).

-- ---------------------------------------------------------------------------------------------
-- DEVICE_REUSE: the merchant's own orders
-- ---------------------------------------------------------------------------------------------

ALTER TABLE shield.assessments
  ADD COLUMN device_hmac text CHECK (device_hmac IS NULL OR device_hmac ~ '^[0-9a-f]{64}$');
COMMENT ON COLUMN shield.assessments.device_hmac IS
  'Device pseudonym of the order (checkout consent, shield.device_reuse on; beta D6); NULL none or forgotten after 30 days';
CREATE INDEX assessments_device_idx ON shield.assessments (tenant_id, device_hmac, placed_at) WHERE device_hmac IS NOT NULL;
CREATE INDEX assessments_device_age_idx ON shield.assessments (created_at) WHERE device_hmac IS NOT NULL;

-- ---------------------------------------------------------------------------------------------
-- DEVICE_REUSE: the network table (cross-tenant, SECURITY DEFINER access only, like 0002's)
-- ---------------------------------------------------------------------------------------------

CREATE TABLE shield.network_devices (
  id               uuid PRIMARY KEY,
  device_hmac      text NOT NULL,                        -- contracts.DeviceHMAC: never the device code
  phone_hmac       text NOT NULL,
  pepper_version   smallint NOT NULL,
  contributor_hmac text NOT NULL,                        -- HMAC(pepper, 'tenant:'||tenant_id)
  order_key        text NOT NULL UNIQUE,                 -- HMAC(pepper, 'order:'||order_id)
  seen_at          timestamptz NOT NULL,                 -- the order's placement
  created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX network_devices_device_idx ON shield.network_devices (device_hmac, seen_at);
CREATE INDEX network_devices_phone_idx ON shield.network_devices (phone_hmac);
CREATE INDEX network_devices_age_idx ON shield.network_devices (seen_at);
ALTER TABLE shield.network_devices ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON shield.network_devices FROM PUBLIC;
COMMENT ON TABLE shield.network_devices IS 'Network device sightings (beta D6): device, phone and contributor pseudonyms of orders that may reach the network; kept 30 days.';

CREATE FUNCTION shield.net_record_device(p_id uuid, p_order_key text, p_device_hmac text, p_phone_hmac text,
  p_pepper_version smallint, p_contributor text, p_seen_at timestamptz)
RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE n int;
BEGIN
  INSERT INTO shield.network_devices (id, device_hmac, phone_hmac, pepper_version, contributor_hmac, order_key, seen_at)
  VALUES (p_id, p_device_hmac, p_phone_hmac, p_pepper_version, p_contributor, p_order_key, p_seen_at)
  ON CONFLICT (order_key) DO NOTHING;
  GET DIAGNOSTICS n = ROW_COUNT;
  RETURN n > 0;
END $$;

-- DEVICE_REUSE for one device as seen by p_requester: the distinct phone numbers other than p_phone_hmac the device
-- placed orders with in (p_as_of − window, p_as_of] — the requester's own (p_own_phones, from its assessments) always,
-- other merchants' only when they come from ≥ greatest(2, p_min_merchants) distinct other merchants (the floor is
-- enforced here, as in net_signals: the function is the privacy boundary). The window is capped at 720 hours, the
-- device pseudonym's retention. Counts only.
CREATE FUNCTION shield.net_device_signals(p_device_hmac text, p_pepper_version smallint, p_phone_hmac text, p_requester text,
  p_as_of timestamptz, p_window_hours int, p_min_merchants int, p_exclude_order_key text, p_participation boolean,
  p_own_phones text[])
RETURNS TABLE (phones int, k_other int, suppressed boolean)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  WITH prm AS (
    SELECT greatest(2, p_min_merchants) AS mm, least(greatest(1, coalesce(p_window_hours, 1)), 720) AS wh
  ), d AS (
    SELECT n.contributor_hmac, n.phone_hmac FROM shield.network_devices n, prm
    WHERE p_participation AND n.device_hmac = p_device_hmac AND n.pepper_version = p_pepper_version
      AND n.contributor_hmac <> p_requester AND n.phone_hmac <> coalesce(p_phone_hmac, '')
      AND n.order_key <> coalesce(p_exclude_order_key, '')
      AND n.seen_at > p_as_of - make_interval(hours => prm.wh) AND n.seen_at <= p_as_of
  ), k AS (
    SELECT count(DISTINCT contributor_hmac)::int AS k FROM d
  ), u AS (
    SELECT o AS phone_hmac FROM unnest(coalesce(p_own_phones, '{}'::text[])) o WHERE o <> coalesce(p_phone_hmac, '')
    UNION
    SELECT d.phone_hmac FROM d, k, prm WHERE k.k >= prm.mm
  )
  SELECT (SELECT count(*)::int FROM u),
         CASE WHEN k.k >= prm.mm THEN k.k ELSE 0 END,
         (k.k > 0 AND k.k < prm.mm)
  FROM prm, k
$$;

-- Retention of the device sightings (30 days, contracts.DeviceKeyRetention; the daily shield.purge_network).
CREATE FUNCTION shield.net_purge_devices(p_before timestamptz)
RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE n bigint;
BEGIN
  DELETE FROM shield.network_devices WHERE seen_at < p_before OR created_at < p_before; GET DIAGNOSTICS n = ROW_COUNT;
  RETURN n;
END $$;

-- Size of the device sightings (ops health, the alpha purge's dry run).
CREATE FUNCTION shield.net_device_stats()
RETURNS bigint
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT count(*) FROM shield.network_devices
$$;

-- The erasures and the provenance withdrawal take the device sightings too (same signatures and results as 0002/0008).
CREATE OR REPLACE FUNCTION shield.net_erase_phone(p_phone_hmac text)
RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE a bigint; b bigint; c bigint; d bigint;
BEGIN
  DELETE FROM shield.network_outcomes WHERE phone_hmac = p_phone_hmac; GET DIAGNOSTICS a = ROW_COUNT;
  DELETE FROM shield.network_orders WHERE phone_hmac = p_phone_hmac; GET DIAGNOSTICS b = ROW_COUNT;
  DELETE FROM shield.network_blacklist WHERE phone_hmac = p_phone_hmac; GET DIAGNOSTICS c = ROW_COUNT;
  DELETE FROM shield.network_devices WHERE phone_hmac = p_phone_hmac; GET DIAGNOSTICS d = ROW_COUNT;
  RETURN a + b + c + d;
END $$;

CREATE OR REPLACE FUNCTION shield.net_erase_contribution(p_phone_hmac text, p_contributor text)
RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE a bigint; b bigint; c bigint; d bigint;
BEGIN
  DELETE FROM shield.network_outcomes WHERE phone_hmac = p_phone_hmac AND contributor_hmac = p_contributor; GET DIAGNOSTICS a = ROW_COUNT;
  DELETE FROM shield.network_orders WHERE phone_hmac = p_phone_hmac AND contributor_hmac = p_contributor; GET DIAGNOSTICS b = ROW_COUNT;
  DELETE FROM shield.network_blacklist WHERE phone_hmac = p_phone_hmac AND contributor_hmac = p_contributor; GET DIAGNOSTICS c = ROW_COUNT;
  DELETE FROM shield.network_devices WHERE phone_hmac = p_phone_hmac AND contributor_hmac = p_contributor; GET DIAGNOSTICS d = ROW_COUNT;
  RETURN a + b + c + d;
END $$;

CREATE OR REPLACE FUNCTION shield.net_withdraw_orders(p_contributor text, p_order_keys text[])
RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE a bigint; b bigint; c bigint;
BEGIN
  DELETE FROM shield.network_outcomes WHERE contributor_hmac = p_contributor AND order_key = ANY(p_order_keys); GET DIAGNOSTICS a = ROW_COUNT;
  DELETE FROM shield.network_orders WHERE contributor_hmac = p_contributor AND order_key = ANY(p_order_keys); GET DIAGNOSTICS b = ROW_COUNT;
  DELETE FROM shield.network_devices WHERE contributor_hmac = p_contributor AND order_key = ANY(p_order_keys); GET DIAGNOSTICS c = ROW_COUNT;
  RETURN a + b + c;
END $$;

REVOKE ALL ON FUNCTION shield.net_record_device(uuid, text, text, text, smallint, text, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION shield.net_device_signals(text, smallint, text, text, timestamptz, int, int, text, boolean, text[]) FROM PUBLIC;
REVOKE ALL ON FUNCTION shield.net_purge_devices(timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION shield.net_device_stats() FROM PUBLIC;
REVOKE ALL ON FUNCTION shield.net_erase_phone(text) FROM PUBLIC;
REVOKE ALL ON FUNCTION shield.net_erase_contribution(text, text) FROM PUBLIC;
REVOKE ALL ON FUNCTION shield.net_withdraw_orders(text, text[]) FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA shield).

-- ---------------------------------------------------------------------------------------------
-- Calibration snapshots (fraud-scoring §9; tenant table)
-- ---------------------------------------------------------------------------------------------

CREATE TABLE shield.calibration_snapshots (
  id            uuid PRIMARY KEY,
  tenant_id     uuid NOT NULL REFERENCES platform.tenants(id),
  day           date NOT NULL,                              -- UTC day the snapshot was computed for
  window_start  timestamptz NOT NULL,
  window_end    timestamptz NOT NULL,
  labelled      int NOT NULL CHECK (labelled >= 0),
  refused       int NOT NULL CHECK (refused >= 0 AND refused <= labelled),
  p_sum         double precision NOT NULL DEFAULT 0,          -- Σ p
  brier_sum     double precision NOT NULL DEFAULT 0,          -- Σ (p − y)²
  log_loss_sum  double precision NOT NULL DEFAULT 0,          -- Σ −(y ln p + (1 − y) ln(1 − p))
  bins          jsonb NOT NULL DEFAULT '[]',                  -- ten bins of p: [{labelled, refused, p_sum}]
  bands         jsonb NOT NULL DEFAULT '{}',                  -- per decision: {labelled, refused, p_sum, brier_sum}
  models        jsonb NOT NULL DEFAULT '{}',                  -- per model_version: the same sums
  hist          jsonb NOT NULL DEFAULT '{}',                  -- 100 bins of p: {"neg": [...], "pos": [...]} (ROC-AUC)
  min_labels    int NOT NULL,
  computed_at   timestamptz NOT NULL,
  UNIQUE (tenant_id, day)
);
CREATE INDEX calibration_snapshots_day_idx ON shield.calibration_snapshots (tenant_id, day DESC);
SELECT platform.enable_tenant_rls('shield.calibration_snapshots');
COMMENT ON TABLE shield.calibration_snapshots IS 'Daily calibration sums per workspace (fraud-scoring §9, beta D6): aggregates only.';
