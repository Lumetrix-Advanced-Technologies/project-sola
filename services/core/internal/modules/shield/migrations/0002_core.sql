-- owletly shield: tenant tables (forced RLS) and network tables (cross-tenant, SECURITY DEFINER access only).
-- kb/architecture/fraud-scoring.md §3.7, §6, §10 · data-model §4.6 · D-049 · ADR-0010.

-- ---------------------------------------------------------------------------------------------
-- Tenant tables
-- ---------------------------------------------------------------------------------------------

CREATE TABLE shield.assessments (
  id                uuid PRIMARY KEY,
  tenant_id         uuid NOT NULL REFERENCES platform.tenants(id),
  order_id          uuid NOT NULL,                       -- sales order (no FK across schemas, D-048)
  contact_id        uuid,                                -- crm contact
  phone_hmac        text,                                -- HMAC(pepper, E.164); never the raw phone
  pepper_version    smallint NOT NULL DEFAULT 1,
  trigger           text NOT NULL CHECK (trigger IN ('order','amended','reassess','port','seed')),
  model_version     text NOT NULL,
  score             int NOT NULL CHECK (score BETWEEN 0 AND 100),
  decision          text NOT NULL CHECK (decision IN ('auto_approve','voice_confirm','advance_fee')),
  decision_basis    text NOT NULL CHECK (decision_basis IN ('score','prepaid','new_customer_policy','blacklist_rule')),
  probability       double precision NOT NULL CHECK (probability > 0 AND probability < 1),
  confidence        double precision NOT NULL CHECK (confidence >= 0 AND confidence < 1),
  reasons           jsonb NOT NULL DEFAULT '[]',
  inputs            jsonb NOT NULL DEFAULT '{}',         -- snapshot (no raw phone, no other merchant identity)
  amount_minor      bigint NOT NULL,
  currency          char(3) NOT NULL DEFAULT 'BDT',
  advance_fee_minor bigint CHECK (advance_fee_minor IS NULL OR advance_fee_minor >= 0),
  placed_at         timestamptz NOT NULL,                -- order confirmation time (own velocity)
  settings_hash     text,
  overridden_by     text,
  override_decision text CHECK (override_decision IS NULL OR override_decision IN ('auto_approve','voice_confirm','advance_fee','cancel')),
  override_reason   text,
  overridden_at     timestamptz,
  created_at        timestamptz NOT NULL
);
CREATE INDEX assessments_order_idx ON shield.assessments (tenant_id, order_id, created_at DESC);
CREATE INDEX assessments_created_idx ON shield.assessments (tenant_id, created_at DESC, id DESC);
CREATE INDEX assessments_phone_idx ON shield.assessments (tenant_id, phone_hmac, placed_at);
SELECT platform.enable_tenant_rls('shield.assessments');
COMMENT ON TABLE shield.assessments IS 'One row per SRS-2 assessment; re-assessment writes a new row (fraud-scoring §6).';

CREATE TABLE shield.verifications (
  id                 uuid PRIMARY KEY,
  tenant_id          uuid NOT NULL REFERENCES platform.tenants(id),
  order_id           uuid NOT NULL,
  contact_id         uuid,
  assessment_id      uuid NOT NULL REFERENCES shield.assessments(id),
  decision           text NOT NULL CHECK (decision IN ('auto_approve','voice_confirm','advance_fee')),
  state              text NOT NULL CHECK (state IN ('assessing','voice_pending','calling','retry_wait','exhausted',
                       'advance_pending','awaiting_payment','paid','expired','manual_review','approved','rejected')),
  voice_attempts     int NOT NULL DEFAULT 0,
  voice_attempt_base int NOT NULL DEFAULT 0,          -- attempts before the latest (re)start; exhaustion counts from here
  next_attempt_at    timestamptz,
  review_reason      text,
  advance_due_at     timestamptz,
  advance_paid_at    timestamptz,
  outcome_reason     text,
  last_voice_outcome text,
  version            int NOT NULL DEFAULT 1,
  created_at         timestamptz NOT NULL,
  updated_at         timestamptz NOT NULL,
  UNIQUE (tenant_id, order_id)
);
CREATE INDEX verifications_state_idx ON shield.verifications (tenant_id, state, updated_at DESC);
SELECT platform.enable_tenant_rls('shield.verifications');
COMMENT ON TABLE shield.verifications IS 'Verification state machine per order (fraud-scoring §10).';

CREATE TABLE shield.voice_calls (
  id               uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL REFERENCES platform.tenants(id),
  verification_id  uuid NOT NULL REFERENCES shield.verifications(id),
  order_id         uuid NOT NULL,
  attempt          int NOT NULL CHECK (attempt >= 1),
  provider         text NOT NULL,
  provider_call_id text,
  status           text NOT NULL CHECK (status IN ('queued','ringing','answered','confirmed','declined','no_answer','failed')),
  outcome          text,                                 -- raw provider outcome (confirmed/declined/address_changed/unclear)
  script           jsonb NOT NULL DEFAULT '{}',          -- owletly-brain VoiceScript {turns, ssml, language, provider}
  dtmf             text,
  transcript       text,
  new_address      text,
  duration_s       int,
  polls            int NOT NULL DEFAULT 0,
  started_at       timestamptz,
  ended_at         timestamptz,
  created_at       timestamptz NOT NULL,
  updated_at       timestamptz NOT NULL,
  UNIQUE (tenant_id, order_id, attempt),
  UNIQUE (tenant_id, provider, provider_call_id)
);
CREATE INDEX voice_calls_created_idx ON shield.voice_calls (tenant_id, created_at DESC, id DESC);
SELECT platform.enable_tenant_rls('shield.voice_calls');

CREATE TABLE shield.advance_payments (
  id                  uuid PRIMARY KEY,
  tenant_id           uuid NOT NULL REFERENCES platform.tenants(id),
  verification_id     uuid NOT NULL REFERENCES shield.verifications(id),
  order_id            uuid NOT NULL,
  attempt             int NOT NULL CHECK (attempt >= 1),
  provider            text NOT NULL CHECK (provider IN ('bkash','nagad')),
  amount_minor        bigint NOT NULL CHECK (amount_minor > 0),
  currency            char(3) NOT NULL,
  mode                text NOT NULL CHECK (mode IN ('delivery_charge','percent','manual')),
  provider_payment_id text,
  payment_url         text,                               -- wallet checkout URL
  link_url            text,                               -- checkout advance-fee page (contracts.Links)
  link_jti            uuid,
  status              text NOT NULL CHECK (status IN ('initiated','paid','failed','expired','cancelled','refunded')),
  trx_id              text,
  failure_code        text,
  paid_amount_minor   bigint,
  unallocated         boolean NOT NULL DEFAULT false,     -- paid after expiry/cancel or twice: customer advance to refund or reinstate
  expires_at          timestamptz NOT NULL,
  paid_at             timestamptz,
  refunded_at         timestamptz,
  refund_ref          text,
  notified_at         timestamptz,                        -- payment link sent to the customer (contracts.Messenger)
  reminded_at         timestamptz,
  return_url          text,                               -- where the wallet callback sends the customer back
  created_at          timestamptz NOT NULL,
  updated_at          timestamptz NOT NULL,
  UNIQUE (tenant_id, order_id, attempt),
  UNIQUE (tenant_id, provider, provider_payment_id),
  UNIQUE (tenant_id, provider, trx_id)
);
CREATE UNIQUE INDEX advance_payments_one_paid ON shield.advance_payments (tenant_id, order_id) WHERE status IN ('paid','refunded') AND NOT unallocated;
CREATE INDEX advance_payments_created_idx ON shield.advance_payments (tenant_id, created_at DESC, id DESC);
SELECT platform.enable_tenant_rls('shield.advance_payments');

CREATE TABLE shield.shipments (
  id                  uuid PRIMARY KEY,
  tenant_id           uuid NOT NULL REFERENCES platform.tenants(id),
  order_id            uuid NOT NULL,
  attempt             int NOT NULL DEFAULT 1,
  courier             text NOT NULL,
  merchant_ref        text NOT NULL,
  consignment_id      text,
  tracking_code       text,
  status              text NOT NULL CHECK (status IN ('booked','in_transit','delivered','returned','cancelled')),
  courier_status      text,
  cod_amount_minor    bigint NOT NULL CHECK (cod_amount_minor >= 0),
  delivery_fee_minor  bigint NOT NULL DEFAULT 0,
  return_fee_minor    bigint NOT NULL DEFAULT 0,
  cod_collected_minor bigint,
  cod_fee_minor       bigint,                             -- courier COD charge (from the payout)
  currency            char(3) NOT NULL DEFAULT 'BDT',
  events              jsonb NOT NULL DEFAULT '[]',
  return_reason       text,
  settlement_id       text,                               -- courier payout that settled this parcel
  settled_at          timestamptz,
  source              text NOT NULL CHECK (source IN ('auto','manual','seed')),
  booked_by           text,
  track_failures      int NOT NULL DEFAULT 0,
  needs_attention     boolean NOT NULL DEFAULT false,
  last_tracked_at     timestamptz,
  booked_at           timestamptz NOT NULL,
  picked_up_at        timestamptz,
  delivered_at        timestamptz,
  returned_at         timestamptz,
  cancelled_at        timestamptz,
  created_at          timestamptz NOT NULL,
  updated_at          timestamptz NOT NULL,
  UNIQUE (tenant_id, courier, tracking_code),
  UNIQUE (tenant_id, order_id, attempt)
);
CREATE UNIQUE INDEX shipments_one_active ON shield.shipments (tenant_id, order_id) WHERE status <> 'cancelled';
CREATE INDEX shipments_created_idx ON shield.shipments (tenant_id, created_at DESC, id DESC);
CREATE INDEX shipments_status_idx ON shield.shipments (tenant_id, status);
SELECT platform.enable_tenant_rls('shield.shipments');

CREATE TABLE shield.courier_history_cache (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id),
  phone_hmac  text NOT NULL,
  provider    text NOT NULL,
  delivered   int NOT NULL DEFAULT 0,
  returned    int NOT NULL DEFAULT 0,
  cancelled   int NOT NULL DEFAULT 0,
  fetched_at  timestamptz NOT NULL,
  UNIQUE (tenant_id, phone_hmac, provider)
);
SELECT platform.enable_tenant_rls('shield.courier_history_cache');
COMMENT ON TABLE shield.courier_history_cache IS 'Courier CustomerHistory per phone_hmac (TTL courier_history_cache_ttl_hours).';

CREATE TABLE shield.local_outcomes (
  id             uuid PRIMARY KEY,
  tenant_id      uuid NOT NULL REFERENCES platform.tenants(id),
  order_id       uuid NOT NULL,
  contact_id     uuid,
  phone_hmac     text NOT NULL,
  pepper_version smallint NOT NULL DEFAULT 1,
  outcome        text NOT NULL CHECK (outcome IN ('delivered','refused','returned')),
  occurred_at    timestamptz NOT NULL,
  source         text NOT NULL CHECK (source IN ('event','backfill','seed')),
  created_at     timestamptz NOT NULL,
  UNIQUE (tenant_id, order_id)
);
CREATE INDEX local_outcomes_phone_idx ON shield.local_outcomes (tenant_id, phone_hmac);
SELECT platform.enable_tenant_rls('shield.local_outcomes');
COMMENT ON TABLE shield.local_outcomes IS 'Merchant-local history (Dl, Rl): one row per finished order, projected from sales events (fraud-scoring §3.3).';

CREATE TABLE shield.blacklist_reports (
  id           uuid PRIMARY KEY,                         -- same id as the network_blacklist row
  tenant_id    uuid NOT NULL REFERENCES platform.tenants(id),
  order_id     uuid,
  contact_id   uuid,
  phone_hmac   text NOT NULL,
  reason_code  text NOT NULL,
  note         text,
  status       text NOT NULL CHECK (status IN ('active','withdrawn','rejected')),
  verified     boolean NOT NULL DEFAULT false,
  verified_at  timestamptz,
  verified_by  text,
  created_by   text,
  expires_at   timestamptz NOT NULL,
  withdrawn_at timestamptz,
  created_at   timestamptz NOT NULL,
  updated_at   timestamptz NOT NULL
);
CREATE UNIQUE INDEX blacklist_reports_one_active ON shield.blacklist_reports (tenant_id, phone_hmac) WHERE status = 'active';
CREATE INDEX blacklist_reports_created_idx ON shield.blacklist_reports (tenant_id, created_at DESC, id DESC);
SELECT platform.enable_tenant_rls('shield.blacklist_reports');
COMMENT ON TABLE shield.blacklist_reports IS 'Tenant-local view of what this merchant reported to the network blacklist.';

-- ---------------------------------------------------------------------------------------------
-- Network tables (D-049): cross-tenant by design, no raw PII, no tenant ids.
-- RLS is ENABLED (not forced) with NO policies: the runtime role owletly_app sees and writes zero rows
-- even though the migration runner grants it DML on the schema; only the SECURITY DEFINER
-- functions below (owned by the schema owner, which bypasses non-forced RLS) touch them.
-- ---------------------------------------------------------------------------------------------

CREATE TABLE shield.network_outcomes (
  id               uuid PRIMARY KEY,
  phone_hmac       text NOT NULL,
  pepper_version   smallint NOT NULL,
  contributor_hmac text NOT NULL,                        -- HMAC(pepper, 'tenant:'||tenant_id): merchants stay anonymous
  order_key        text NOT NULL UNIQUE,                 -- HMAC(pepper, 'order:'||order_id): idempotency + report evidence
  outcome          text NOT NULL CHECK (outcome IN ('delivered','refused','returned')),
  occurred_at      timestamptz NOT NULL,
  created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX network_outcomes_phone_idx ON shield.network_outcomes (phone_hmac, occurred_at);
CREATE INDEX network_outcomes_age_idx ON shield.network_outcomes (occurred_at);
ALTER TABLE shield.network_outcomes ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON shield.network_outcomes FROM PUBLIC;

CREATE TABLE shield.network_orders (
  id               uuid PRIMARY KEY,
  phone_hmac       text NOT NULL,
  pepper_version   smallint NOT NULL,
  contributor_hmac text NOT NULL,
  order_key        text NOT NULL UNIQUE,
  placed_at        timestamptz NOT NULL,
  created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX network_orders_phone_idx ON shield.network_orders (phone_hmac, placed_at);
CREATE INDEX network_orders_age_idx ON shield.network_orders (placed_at);
ALTER TABLE shield.network_orders ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON shield.network_orders FROM PUBLIC;

CREATE TABLE shield.network_blacklist (
  id               uuid PRIMARY KEY,
  phone_hmac       text NOT NULL,
  pepper_version   smallint NOT NULL,
  contributor_hmac text NOT NULL,
  order_key        text,                                 -- cited order (evidence)
  reason_code      text NOT NULL,
  verified         boolean NOT NULL DEFAULT false,
  verified_at      timestamptz,
  verified_by      text CHECK (verified_by IS NULL OR verified_by IN ('evidence','ops')),
  status           text NOT NULL DEFAULT 'active' CHECK (status IN ('active','withdrawn','rejected')),
  shared           boolean NOT NULL DEFAULT true,       -- false: reporter does not participate (counts for itself only)
  created_at       timestamptz NOT NULL,
  expires_at       timestamptz NOT NULL,
  updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX network_blacklist_one_active ON shield.network_blacklist (contributor_hmac, phone_hmac) WHERE status = 'active';
CREATE INDEX network_blacklist_phone_idx ON shield.network_blacklist (phone_hmac);
ALTER TABLE shield.network_blacklist ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON shield.network_blacklist FROM PUBLIC;

-- Webhook routing: provider reference → tenant (providers post one global webhook without our tenant).
CREATE TABLE shield.hook_routes (
  kind       text NOT NULL CHECK (kind IN ('courier','wallet','telephony')),
  provider   text NOT NULL,
  ref        text NOT NULL,
  tenant_id  uuid NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (kind, provider, ref)
);
CREATE INDEX hook_routes_age_idx ON shield.hook_routes (created_at);
ALTER TABLE shield.hook_routes ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON shield.hook_routes FROM PUBLIC;

-- ---------------------------------------------------------------------------------------------
-- SECURITY DEFINER access functions (the only way in or out of the network tables)
-- ---------------------------------------------------------------------------------------------

-- Aggregates of fraud-scoring §3.1 / §3.4 / §3.5 for one phone, as seen by p_requester.
CREATE FUNCTION shield.net_signals(
  p_phone_hmac text, p_pepper_version smallint, p_requester text, p_as_of timestamptz,
  p_half_life_days double precision, p_max_age_days int, p_min_merchants int, p_velocity_hours int,
  p_exclude_order_key text, p_participation boolean, p_blacklist_ttl_days int)
RETURNS TABLE (dnet_w double precision, rnet_w double precision, k_other int, suppressed boolean,
               v_other int, k_velocity int, b_total int, b_own int)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  WITH o AS (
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
    CASE WHEN k.k >= p_min_merchants THEN coalesce((SELECT sum(w) FROM o WHERE outcome = 'delivered'), 0) ELSE 0 END,
    CASE WHEN k.k >= p_min_merchants THEN coalesce((SELECT sum(w) FROM o WHERE outcome IN ('refused','returned')), 0) ELSE 0 END,
    CASE WHEN k.k >= p_min_merchants THEN k.k ELSE 0 END,
    (k.k > 0 AND k.k < p_min_merchants),
    CASE WHEN kv.k >= p_min_merchants THEN kv.n ELSE 0 END,
    CASE WHEN kv.k >= p_min_merchants THEN kv.k ELSE 0 END,
    (SELECT count(*)::int FROM bl),
    (SELECT count(*)::int FROM bl WHERE contributor_hmac = p_requester)
  FROM k, kv
$$;

CREATE FUNCTION shield.net_record_outcome(p_id uuid, p_order_key text, p_phone_hmac text, p_pepper_version smallint,
  p_contributor text, p_outcome text, p_occurred_at timestamptz)
RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE n int;
BEGIN
  INSERT INTO shield.network_outcomes (id, phone_hmac, pepper_version, contributor_hmac, order_key, outcome, occurred_at)
  VALUES (p_id, p_phone_hmac, p_pepper_version, p_contributor, p_order_key, p_outcome, p_occurred_at)
  ON CONFLICT (order_key) DO NOTHING;
  GET DIAGNOSTICS n = ROW_COUNT;
  RETURN n > 0;
END $$;

CREATE FUNCTION shield.net_record_order(p_id uuid, p_order_key text, p_phone_hmac text, p_pepper_version smallint,
  p_contributor text, p_placed_at timestamptz)
RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE n int;
BEGIN
  INSERT INTO shield.network_orders (id, phone_hmac, pepper_version, contributor_hmac, order_key, placed_at)
  VALUES (p_id, p_phone_hmac, p_pepper_version, p_contributor, p_order_key, p_placed_at)
  ON CONFLICT (order_key) DO NOTHING;
  GET DIAGNOSTICS n = ROW_COUNT;
  RETURN n > 0;
END $$;

-- Adds (or returns the contributor's existing active) report for a phone; returns the active report id.
CREATE FUNCTION shield.net_blacklist_add(p_id uuid, p_phone_hmac text, p_pepper_version smallint, p_contributor text,
  p_order_key text, p_reason text, p_verified boolean, p_verified_by text, p_created_at timestamptz, p_expires_at timestamptz,
  p_shared boolean)
RETURNS uuid
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE existing uuid;
BEGIN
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

-- Changes the status / verification of the contributor's own report (ops verification goes through the reporter's tenant).
CREATE FUNCTION shield.net_blacklist_update(p_id uuid, p_contributor text, p_status text, p_verified boolean,
  p_verified_by text, p_at timestamptz)
RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE n int;
BEGIN
  UPDATE shield.network_blacklist
     SET status = p_status,
         verified = p_verified,
         verified_at = CASE WHEN p_verified AND NOT verified THEN p_at WHEN NOT p_verified THEN NULL ELSE verified_at END,
         verified_by = CASE WHEN p_verified THEN coalesce(p_verified_by, verified_by) ELSE NULL END,
         updated_at = p_at
   WHERE id = p_id AND contributor_hmac = p_contributor;
  GET DIAGNOSTICS n = ROW_COUNT;
  RETURN n > 0;
END $$;

-- Retention (network_max_age_days) and expired reports.
CREATE FUNCTION shield.net_purge(p_before timestamptz, p_now timestamptz)
RETURNS TABLE (outcomes bigint, orders bigint, reports bigint, routes bigint)
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE a bigint; b bigint; c bigint; d bigint;
BEGIN
  DELETE FROM shield.network_outcomes WHERE occurred_at < p_before; GET DIAGNOSTICS a = ROW_COUNT;
  DELETE FROM shield.network_orders WHERE placed_at < p_before; GET DIAGNOSTICS b = ROW_COUNT;
  DELETE FROM shield.network_blacklist WHERE expires_at < p_now OR created_at < p_before; GET DIAGNOSTICS c = ROW_COUNT;
  DELETE FROM shield.hook_routes WHERE created_at < p_before; GET DIAGNOSTICS d = ROW_COUNT;
  RETURN QUERY SELECT a, b, c, d;
END $$;

-- Verified data-subject erasure of one pseudonymous phone across the network (security.md §6.5).
CREATE FUNCTION shield.net_erase_phone(p_phone_hmac text)
RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE a bigint; b bigint; c bigint;
BEGIN
  DELETE FROM shield.network_outcomes WHERE phone_hmac = p_phone_hmac; GET DIAGNOSTICS a = ROW_COUNT;
  DELETE FROM shield.network_orders WHERE phone_hmac = p_phone_hmac; GET DIAGNOSTICS b = ROW_COUNT;
  DELETE FROM shield.network_blacklist WHERE phone_hmac = p_phone_hmac; GET DIAGNOSTICS c = ROW_COUNT;
  RETURN a + b + c;
END $$;

-- A merchant's own contribution for one phone (crm erasure of a contact of that merchant).
CREATE FUNCTION shield.net_erase_contribution(p_phone_hmac text, p_contributor text)
RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE a bigint; b bigint; c bigint;
BEGIN
  DELETE FROM shield.network_outcomes WHERE phone_hmac = p_phone_hmac AND contributor_hmac = p_contributor; GET DIAGNOSTICS a = ROW_COUNT;
  DELETE FROM shield.network_orders WHERE phone_hmac = p_phone_hmac AND contributor_hmac = p_contributor; GET DIAGNOSTICS b = ROW_COUNT;
  DELETE FROM shield.network_blacklist WHERE phone_hmac = p_phone_hmac AND contributor_hmac = p_contributor; GET DIAGNOSTICS c = ROW_COUNT;
  RETURN a + b + c;
END $$;

-- Size of the network ledger (ops health; aggregates only).
CREATE FUNCTION shield.net_stats()
RETURNS TABLE (outcomes bigint, orders bigint, reports bigint, contributors bigint)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT (SELECT count(*) FROM shield.network_outcomes), (SELECT count(*) FROM shield.network_orders),
         (SELECT count(*) FROM shield.network_blacklist WHERE status = 'active'),
         (SELECT count(DISTINCT contributor_hmac) FROM shield.network_outcomes)
$$;

CREATE FUNCTION shield.route_put(p_kind text, p_provider text, p_ref text, p_tenant uuid)
RETURNS void
LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  INSERT INTO shield.hook_routes (kind, provider, ref, tenant_id) VALUES (p_kind, p_provider, p_ref, p_tenant)
  ON CONFLICT (kind, provider, ref) DO NOTHING
$$;

CREATE FUNCTION shield.route_get(p_kind text, p_provider text, p_ref text)
RETURNS uuid
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT tenant_id FROM shield.hook_routes WHERE kind = p_kind AND provider = p_provider AND ref = p_ref
$$;

REVOKE ALL ON FUNCTION shield.net_signals(text, smallint, text, timestamptz, double precision, int, int, int, text, boolean, int) FROM PUBLIC;
REVOKE ALL ON FUNCTION shield.net_record_outcome(uuid, text, text, smallint, text, text, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION shield.net_record_order(uuid, text, text, smallint, text, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION shield.net_blacklist_add(uuid, text, smallint, text, text, text, boolean, text, timestamptz, timestamptz, boolean) FROM PUBLIC;
REVOKE ALL ON FUNCTION shield.net_erase_contribution(text, text) FROM PUBLIC;
REVOKE ALL ON FUNCTION shield.net_blacklist_update(uuid, text, text, boolean, text, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION shield.net_purge(timestamptz, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION shield.net_erase_phone(text) FROM PUBLIC;
REVOKE ALL ON FUNCTION shield.net_stats() FROM PUBLIC;
REVOKE ALL ON FUNCTION shield.route_put(text, text, text, uuid) FROM PUBLIC;
REVOKE ALL ON FUNCTION shield.route_get(text, text, text) FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA shield).
