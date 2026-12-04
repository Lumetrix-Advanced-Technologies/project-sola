-- owletly shield: fixes from the second independent review (2026-11-27). Applied migrations are never
-- edited; changes go here.

-- ---------------------------------------------------------------------------------------------
-- Blacklist reports expire (blacklist_report_ttl_days). An expired report used to stay 'active' in
-- the merchant's table, so the merchant could never report the customer again; it is now closed as
-- 'expired' (which also frees the one-active-report-per-customer index).
-- ---------------------------------------------------------------------------------------------
ALTER TABLE shield.blacklist_reports DROP CONSTRAINT blacklist_reports_status_check;
ALTER TABLE shield.blacklist_reports ADD CONSTRAINT blacklist_reports_status_check
  CHECK (status IN ('active','withdrawn','rejected','expired'));

-- net_blacklist_add returned the contributor's existing 'active' report even after it expired (the
-- daily purge had not run yet), so a fresh report reused a dead id. Expired rows of this contributor
-- for the phone are deleted first (retention would delete them anyway) and never returned.
-- Same signature: CREATE OR REPLACE keeps owner and grants.
CREATE OR REPLACE FUNCTION shield.net_blacklist_add(p_id uuid, p_phone_hmac text, p_pepper_version smallint, p_contributor text,
  p_order_key text, p_reason text, p_verified boolean, p_verified_by text, p_created_at timestamptz, p_expires_at timestamptz,
  p_shared boolean)
RETURNS uuid
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE existing uuid;
BEGIN
  DELETE FROM shield.network_blacklist
   WHERE contributor_hmac = p_contributor AND phone_hmac = p_phone_hmac AND status = 'active' AND expires_at <= p_created_at;
  SELECT id INTO existing FROM shield.network_blacklist
   WHERE contributor_hmac = p_contributor AND phone_hmac = p_phone_hmac AND status = 'active';
  IF existing IS NOT NULL THEN
    RETURN existing;
  END IF;
  INSERT INTO shield.network_blacklist (id, phone_hmac, pepper_version, contributor_hmac, order_key, reason_code, verified,
    verified_at, verified_by, status, shared, created_at, expires_at, updated_at)
  VALUES (p_id, p_phone_hmac, p_pepper_version, p_contributor, p_order_key, p_reason, p_verified,
    CASE WHEN p_verified THEN p_created_at END, CASE WHEN p_verified THEN p_verified_by END, 'active', p_shared, p_created_at, p_expires_at, p_created_at)
  ON CONFLICT (id) DO NOTHING;
  RETURN p_id;
END $$;
REVOKE ALL ON FUNCTION shield.net_blacklist_add(uuid, text, smallint, text, text, text, boolean, text, timestamptz, timestamptz, boolean) FROM PUBLIC;
