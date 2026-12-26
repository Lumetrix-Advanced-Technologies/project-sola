-- shield 0046 (public beta, track D6 review; ADR-0031, retention schedule R34): every copy of a device pseudonym is kept
-- 30 days from when the order was taken, the moment checkout's consent recorded it (contracts.DeviceKeyRetention), not
-- from when shield wrote its copy. A re-assessment (an amended order, POST /v1/shield/orders/{id}/reassess) writes a new
-- assessment row and copies the pseudonym again; measured from that row's created_at, the copy of an order re-assessed
-- on day 29 would have lived until day 59. checkout's contracts.ShopperNotices.DeviceKey now also says when the consent
-- recorded the pseudonym; the assessment (device_recorded_at) and the network sighting (recorded_at) keep that time,
-- and the daily shield.purge_network blanks or deletes by it.
-- Backfill: rows written before this migration (none deployed) take the earliest time they carry, placement or row
-- creation.
-- Numbered after 0045 (shield's sequence has gaps on purpose; forward-only).
SET LOCAL app.bypass_rls = 'on'; -- every tenant's rows (RLS is forced, also for the table owner)

ALTER TABLE shield.assessments ADD COLUMN device_recorded_at timestamptz;
UPDATE shield.assessments SET device_recorded_at = least(placed_at, created_at) WHERE device_hmac IS NOT NULL;
ALTER TABLE shield.assessments
  ADD CONSTRAINT assessments_device_recorded CHECK (device_hmac IS NULL OR device_recorded_at IS NOT NULL);
COMMENT ON COLUMN shield.assessments.device_recorded_at IS
  'When checkout''s consent recorded device_hmac (the order''s submission; beta D6): the 30 days run from here';
CREATE INDEX assessments_device_recorded_idx ON shield.assessments (device_recorded_at) WHERE device_hmac IS NOT NULL;

ALTER TABLE shield.network_devices ADD COLUMN recorded_at timestamptz;
UPDATE shield.network_devices SET recorded_at = least(seen_at, created_at);
ALTER TABLE shield.network_devices ALTER COLUMN recorded_at SET NOT NULL;
COMMENT ON COLUMN shield.network_devices.recorded_at IS
  'When checkout''s consent recorded the device pseudonym (beta D6): the sighting is deleted 30 days after it';
CREATE INDEX network_devices_recorded_idx ON shield.network_devices (recorded_at);

-- net_record_device takes the consent's time (a new signature: the old one is dropped); never later than the placement.
DROP FUNCTION shield.net_record_device(uuid, text, text, text, smallint, text, timestamptz);
CREATE FUNCTION shield.net_record_device(p_id uuid, p_order_key text, p_device_hmac text, p_phone_hmac text,
  p_pepper_version smallint, p_contributor text, p_seen_at timestamptz, p_recorded_at timestamptz)
RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE n int;
BEGIN
  INSERT INTO shield.network_devices (id, device_hmac, phone_hmac, pepper_version, contributor_hmac, order_key, seen_at, recorded_at)
  VALUES (p_id, p_device_hmac, p_phone_hmac, p_pepper_version, p_contributor, p_order_key, p_seen_at,
          least(coalesce(p_recorded_at, p_seen_at), p_seen_at))
  ON CONFLICT (order_key) DO NOTHING;
  GET DIAGNOSTICS n = ROW_COUNT;
  RETURN n > 0;
END $$;

-- Retention of the device sightings: 30 days from the consent, the placement or the row, whichever came first.
CREATE OR REPLACE FUNCTION shield.net_purge_devices(p_before timestamptz)
RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE n bigint;
BEGIN
  DELETE FROM shield.network_devices WHERE recorded_at < p_before OR seen_at < p_before OR created_at < p_before;
  GET DIAGNOSTICS n = ROW_COUNT;
  RETURN n;
END $$;

REVOKE ALL ON FUNCTION shield.net_record_device(uuid, text, text, text, smallint, text, timestamptz, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION shield.net_purge_devices(timestamptz) FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA shield).
