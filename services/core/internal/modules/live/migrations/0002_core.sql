-- owletly live: live-stream sessions, code mappings (featured products), comments, claims (timed stock locks)
-- and the cross-tenant webhook routing table (live video id -> tenant/session).
-- Conventions: data-model.md §3 (tenant_id right after id, tenant-leading indexes, text + CHECK enums, money in
-- minor units, quantities numeric(18,4), no cross-schema FKs). Business timestamps are written from Deps.Clock
-- (no touch trigger, like crm D-080); rev/changed_at are maintained by a trigger for the live console stream.

-- ---------------------------------------------------------------------------------------------
-- Stream bookkeeping: every insert/update bumps rev and stamps changed_at with the DB clock, so the
-- SSE/feed endpoints can poll "what changed since T" with one clock across all API instances.
-- ---------------------------------------------------------------------------------------------
CREATE FUNCTION live.touch_rev() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'UPDATE' THEN
    NEW.rev := OLD.rev + 1;
  END IF;
  NEW.changed_at := clock_timestamp();
  RETURN NEW;
END $$;

-- ---------------------------------------------------------------------------------------------
-- Sessions: one live video (Facebook page live or Instagram live).
-- ---------------------------------------------------------------------------------------------
CREATE TABLE live.sessions (
  id                uuid PRIMARY KEY,
  tenant_id         uuid NOT NULL REFERENCES platform.tenants(id),
  title             text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
  platform          text NOT NULL CHECK (platform IN ('facebook','instagram')),
  account_id        text NOT NULL DEFAULT '' CHECK (length(account_id) <= 128),        -- page id / IG account id (catalog: channel_account_id)
  external_video_id text NOT NULL DEFAULT '' CHECK (length(external_video_id) <= 128), -- Meta live video / IG live media id
  status            text NOT NULL DEFAULT 'scheduled' CHECK (status IN ('scheduled','live','ended')),
  scheduled_at      timestamptz,
  started_at        timestamptz,
  ended_at          timestamptz,
  lock_ttl_minutes  int CHECK (lock_ttl_minutes IS NULL OR lock_ttl_minutes BETWEEN 1 AND 1440), -- NULL = setting
  code_pattern      text NOT NULL DEFAULT '' CHECK (length(code_pattern) <= 200),                -- '' = setting
  current_code      text NOT NULL DEFAULT '' CHECK (length(current_code) <= 24),                 -- product on screen now
  notes             text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  stats             jsonb NOT NULL DEFAULT '{}'::jsonb,                                          -- snapshot frozen at end
  created_by        text NOT NULL DEFAULT '',
  seeded            boolean NOT NULL DEFAULT false,
  version           int NOT NULL DEFAULT 1,                                                      -- optimistic locking (PATCH)
  rev               int NOT NULL DEFAULT 1,
  changed_at        timestamptz NOT NULL DEFAULT clock_timestamp(),
  created_at        timestamptz NOT NULL DEFAULT now(),
  updated_at        timestamptz NOT NULL DEFAULT now(),
  CHECK (status <> 'live' OR started_at IS NOT NULL),
  CHECK (status <> 'ended' OR ended_at IS NOT NULL)
);
SELECT platform.enable_tenant_rls('live.sessions');
CREATE INDEX sessions_tenant_created_idx ON live.sessions (tenant_id, created_at DESC, id DESC);
CREATE INDEX sessions_tenant_status_idx ON live.sessions (tenant_id, status, created_at DESC);
-- one open session per video and tenant (a finished video id may be reused by nobody else in practice)
CREATE UNIQUE INDEX sessions_open_video_uq ON live.sessions (tenant_id, platform, external_video_id)
  WHERE status <> 'ended' AND external_video_id <> '';
CREATE TRIGGER sessions_rev BEFORE INSERT OR UPDATE ON live.sessions FOR EACH ROW EXECUTE FUNCTION live.touch_rev();
COMMENT ON TABLE live.sessions IS 'Live-selling sessions (scheduled -> live -> ended). stats is a snapshot frozen when the session ends.';

-- ---------------------------------------------------------------------------------------------
-- Code mappings = the session's featured products: code -> product (template or variant).
-- ---------------------------------------------------------------------------------------------
CREATE TABLE live.code_mappings (
  id               uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL REFERENCES platform.tenants(id),
  session_id       uuid NOT NULL REFERENCES live.sessions(id) ON DELETE CASCADE,
  code             text NOT NULL CHECK (code ~ '^[A-Z0-9]{1,24}$'),  -- compact form (A-12 -> A12)
  product_id       uuid NOT NULL,                                     -- stock product (no cross-schema FK, D-048)
  sku              text NOT NULL DEFAULT '',
  name             text NOT NULL DEFAULT '',
  live_price_minor bigint CHECK (live_price_minor IS NULL OR live_price_minor >= 0), -- display only (see live.md §3)
  currency         char(3) NOT NULL DEFAULT 'BDT',
  max_per_customer int CHECK (max_per_customer IS NULL OR max_per_customer BETWEEN 1 AND 100),
  position         int NOT NULL DEFAULT 0,
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, session_id, code)
);
SELECT platform.enable_tenant_rls('live.code_mappings');
CREATE INDEX code_mappings_session_idx ON live.code_mappings (tenant_id, session_id, position);

-- ---------------------------------------------------------------------------------------------
-- Comments (high volume): every comment received on a session video, parsed and classified.
-- ---------------------------------------------------------------------------------------------
CREATE TABLE live.comments (
  id                  uuid PRIMARY KEY,
  tenant_id           uuid NOT NULL REFERENCES platform.tenants(id),
  session_id          uuid NOT NULL REFERENCES live.sessions(id),
  platform            text NOT NULL CHECK (platform IN ('facebook','instagram')),
  external_comment_id text NOT NULL CHECK (length(external_comment_id) BETWEEN 1 AND 160),
  author_external_id  text NOT NULL CHECK (length(author_external_id) BETWEEN 1 AND 128),
  author_name         text NOT NULL DEFAULT '' CHECK (length(author_name) <= 200),
  text                text NOT NULL DEFAULT '' CHECK (length(text) <= 2000),
  source              text NOT NULL DEFAULT 'webhook' CHECK (source IN ('webhook','simulated','seed')),
  parsed              jsonb NOT NULL DEFAULT '{}'::jsonb,
  action              text NOT NULL DEFAULT 'pending'
                      CHECK (action IN ('pending','none','claimed','duplicate','out_of_stock','unknown_code','needs_variant','ignored')),
  action_reason       text NOT NULL DEFAULT '',
  product_id          uuid,
  claim_id            uuid,
  contact_id          uuid,
  reply_kind          text NOT NULL DEFAULT '',
  reply_context       jsonb NOT NULL DEFAULT '{}'::jsonb, -- template facts captured at processing time (never the link)
  reply_status        text NOT NULL DEFAULT 'none' CHECK (reply_status IN ('none','pending','sent','failed','skipped')),
  reply_error         text NOT NULL DEFAULT '',
  replied_at          timestamptz,
  public_reply_status text NOT NULL DEFAULT 'none'
                      CHECK (public_reply_status IN ('none','pending','sent','failed','skipped','unsupported')),
  commented_at        timestamptz NOT NULL,
  processed_at        timestamptz,
  rev                 int NOT NULL DEFAULT 1,
  changed_at          timestamptz NOT NULL DEFAULT clock_timestamp(),
  created_at          timestamptz NOT NULL DEFAULT now(),
  updated_at          timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, platform, external_comment_id)
);
SELECT platform.enable_tenant_rls('live.comments');
CREATE INDEX comments_session_created_idx ON live.comments (tenant_id, session_id, created_at, id);
CREATE INDEX comments_session_changed_idx ON live.comments (tenant_id, session_id, changed_at);
CREATE INDEX comments_pending_idx ON live.comments (tenant_id, created_at) WHERE action = 'pending';
CREATE TRIGGER comments_rev BEFORE INSERT OR UPDATE ON live.comments FOR EACH ROW EXECUTE FUNCTION live.touch_rev();
COMMENT ON TABLE live.comments IS 'Live comments (persisted, not published per item: D-063). parsed = parser output; action = what live did.';

-- ---------------------------------------------------------------------------------------------
-- Claims (= locks in the event catalog): a timed stock lock for one viewer, one per comment.
-- ---------------------------------------------------------------------------------------------
CREATE TABLE live.claims (
  id                 uuid PRIMARY KEY,
  tenant_id          uuid NOT NULL REFERENCES platform.tenants(id),
  session_id         uuid NOT NULL REFERENCES live.sessions(id),
  comment_id         uuid NOT NULL REFERENCES live.comments(id),
  author_external_id text NOT NULL,
  author_name        text NOT NULL DEFAULT '',
  contact_id         uuid,
  product_id         uuid NOT NULL,
  code               text NOT NULL DEFAULT '',
  sku                text NOT NULL DEFAULT '',
  product_name       text NOT NULL DEFAULT '',
  variant_label      text NOT NULL DEFAULT '',
  qty                numeric(18,4) NOT NULL CHECK (qty > 0),
  requested_qty      numeric(18,4) NOT NULL CHECK (requested_qty > 0),
  unit_price_minor   bigint NOT NULL DEFAULT 0 CHECK (unit_price_minor >= 0),
  currency           char(3) NOT NULL DEFAULT 'BDT',
  reservation_ref    text NOT NULL CHECK (length(reservation_ref) BETWEEN 1 AND 200),
  reservation_id     uuid,
  link_id            uuid,                       -- checkout link jti
  checkout_url       text NOT NULL DEFAULT '',   -- bearer link: kept only while locked, cleared afterwards
  status             text NOT NULL DEFAULT 'locked' CHECK (status IN ('locked','ordered','expired','released','cancelled')),
  expires_at         timestamptz NOT NULL,
  order_id           uuid,
  order_number       text NOT NULL DEFAULT '',
  order_total_minor  bigint,
  order_currency     char(3),
  ordered_at         timestamptz,
  expired_at         timestamptz,
  released_at        timestamptz,
  cancelled_at       timestamptz,
  released_by        text NOT NULL DEFAULT '',
  release_reason     text NOT NULL DEFAULT '',
  pinned             boolean NOT NULL DEFAULT false, -- the adopted reservation's TTL was removed on conversion
  seeded             boolean NOT NULL DEFAULT false,
  rev                int NOT NULL DEFAULT 1,
  changed_at         timestamptz NOT NULL DEFAULT clock_timestamp(),
  created_at         timestamptz NOT NULL DEFAULT now(),
  updated_at         timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, comment_id),
  UNIQUE (tenant_id, reservation_ref)
);
SELECT platform.enable_tenant_rls('live.claims');
-- dedupe (same viewer + same product within a session while the claim is open or ordered): last line of defence
CREATE UNIQUE INDEX claims_open_dedupe_uq ON live.claims (tenant_id, session_id, author_external_id, product_id)
  WHERE status IN ('locked','ordered');
CREATE INDEX claims_session_created_idx ON live.claims (tenant_id, session_id, created_at, id);
CREATE INDEX claims_session_changed_idx ON live.claims (tenant_id, session_id, changed_at);
CREATE INDEX claims_tenant_created_idx ON live.claims (tenant_id, created_at DESC, id DESC);
CREATE INDEX claims_locked_expiry_idx ON live.claims (tenant_id, expires_at) WHERE status = 'locked';
CREATE INDEX claims_order_idx ON live.claims (tenant_id, order_id) WHERE order_id IS NOT NULL;
CREATE INDEX claims_contact_idx ON live.claims (tenant_id, contact_id) WHERE contact_id IS NOT NULL;
CREATE TRIGGER claims_rev BEFORE INSERT OR UPDATE ON live.claims FOR EACH ROW EXECUTE FUNCTION live.touch_rev();
COMMENT ON TABLE live.claims IS 'Timed stock locks taken from live comments (event catalog: live.lock.*). reservation_ref = live:<comment_id>.';
COMMENT ON COLUMN live.claims.checkout_url IS 'Signed checkout link (bearer secret). Never logged or published; cleared when the claim leaves locked.';

-- ---------------------------------------------------------------------------------------------
-- Webhook routing: Meta posts one webhook per app without our tenant id. A session with an external video id
-- claims (platform, video_key) here; the webhook resolves the tenant through SECURITY DEFINER functions.
-- Cross-tenant by design (like closer.channel_routes): RLS enabled with no policies, functions only.
-- ---------------------------------------------------------------------------------------------
CREATE TABLE live.video_routes (
  platform   text NOT NULL CHECK (platform IN ('facebook','instagram')),
  video_key  text NOT NULL CHECK (length(video_key) BETWEEN 1 AND 128),
  tenant_id  uuid NOT NULL,
  session_id uuid NOT NULL,
  active     boolean NOT NULL DEFAULT true,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (platform, video_key)
);
ALTER TABLE live.video_routes ENABLE ROW LEVEL SECURITY; -- no policies: owletly_app sees nothing; functions only
REVOKE ALL ON live.video_routes FROM PUBLIC;

-- Claim (or refresh) the route of a session. Returns false when another session owns an active route.
CREATE FUNCTION live.route_claim(p_platform text, p_key text, p_tenant uuid, p_session uuid)
RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE cur_tenant uuid; cur_session uuid; cur_active boolean;
BEGIN
  SELECT tenant_id, session_id, active INTO cur_tenant, cur_session, cur_active
    FROM live.video_routes WHERE platform = p_platform AND video_key = p_key FOR UPDATE;
  IF FOUND AND cur_active AND (cur_tenant <> p_tenant OR cur_session <> p_session) THEN
    RETURN false;
  END IF;
  INSERT INTO live.video_routes (platform, video_key, tenant_id, session_id, active, updated_at)
  VALUES (p_platform, p_key, p_tenant, p_session, true, now())
  ON CONFLICT (platform, video_key) DO UPDATE
    SET tenant_id = EXCLUDED.tenant_id, session_id = EXCLUDED.session_id, active = true, updated_at = now();
  RETURN true;
END $$;

-- Deactivate the routes of a session (idempotent).
CREATE FUNCTION live.route_release(p_tenant uuid, p_session uuid)
RETURNS void
LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  UPDATE live.video_routes SET active = false, updated_at = now()
   WHERE tenant_id = p_tenant AND session_id = p_session AND active
$$;

-- Resolve active routes for candidate video keys (post id, its numeric suffix, IG media id).
CREATE FUNCTION live.route_lookup(p_platform text, p_keys text[])
RETURNS TABLE (video_key text, tenant_id uuid, session_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT r.video_key, r.tenant_id, r.session_id FROM live.video_routes r
   WHERE r.platform = p_platform AND r.video_key = ANY(p_keys) AND r.active
$$;

REVOKE ALL ON FUNCTION live.route_claim(text, text, uuid, uuid) FROM PUBLIC;
REVOKE ALL ON FUNCTION live.route_release(uuid, uuid) FROM PUBLIC;
REVOKE ALL ON FUNCTION live.route_lookup(text, text[]) FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA live).

-- ---------------------------------------------------------------------------------------------
-- Expiry safety net and health: which tenants have locked claims past their expiry (ids and counts only, no
-- row data). The function-level SET scopes the platform bypass to the function call (restored on exit), so it
-- works whatever role owns the function.
-- ---------------------------------------------------------------------------------------------
CREATE FUNCTION live.due_claim_tenants(p_cutoff timestamptz, p_limit int)
RETURNS TABLE (tenant_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT DISTINCT c.tenant_id FROM live.claims c
   WHERE c.status = 'locked' AND c.expires_at <= p_cutoff
   LIMIT greatest(1, least(p_limit, 5000))
$$;

CREATE FUNCTION live.health_counts(p_overdue_before timestamptz)
RETURNS TABLE (live_sessions bigint, locked_claims bigint, overdue_claims bigint, pending_comments bigint)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT (SELECT count(*) FROM live.sessions WHERE status = 'live'),
         (SELECT count(*) FROM live.claims WHERE status = 'locked'),
         (SELECT count(*) FROM live.claims WHERE status = 'locked' AND expires_at < p_overdue_before),
         (SELECT count(*) FROM live.comments WHERE action = 'pending' AND created_at < p_overdue_before)
$$;

REVOKE ALL ON FUNCTION live.due_claim_tenants(timestamptz, int) FROM PUBLIC;
REVOKE ALL ON FUNCTION live.health_counts(timestamptz) FROM PUBLIC;
