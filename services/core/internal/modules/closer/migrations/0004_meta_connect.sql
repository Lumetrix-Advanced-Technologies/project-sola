-- owletly closer: one-click Meta connect (ADR-0025 §4, D-744) and Conversions API events.
-- Tenant tables with FORCED RLS (platform.enable_tenant_rls); tokens only as vault-sealed values (never plaintext);
-- SECURITY DEFINER functions return ids and counters only. Conventions: data-model.md §3.

-- ---------------------------------------------------------------------------------------------
-- Consent sessions: one per "Connect Facebook & Instagram" / "Connect WhatsApp" click (15 minutes, single use).
-- ---------------------------------------------------------------------------------------------
CREATE TABLE closer.meta_sessions (
  id           uuid PRIMARY KEY,
  tenant_id    uuid NOT NULL REFERENCES platform.tenants(id),
  kind         text NOT NULL CHECK (kind IN ('facebook','whatsapp')),
  state_hash   text NOT NULL UNIQUE CHECK (length(state_hash) = 64),     -- sha256 of the state (never the state)
  mode         text NOT NULL CHECK (mode IN ('simulator','live')),
  return_url   text NOT NULL DEFAULT '' CHECK (length(return_url) <= 500),
  code_hash    text NOT NULL DEFAULT '' CHECK (code_hash = '' OR length(code_hash) = 64), -- simulator: the TEST page's code
  picks        jsonb NOT NULL DEFAULT '{}'::jsonb,                        -- simulator: picked asset ids (no secrets)
  decision     text NOT NULL DEFAULT '' CHECK (decision IN ('','allowed','denied')),
  created_by   text NOT NULL DEFAULT '' CHECK (length(created_by) <= 200),
  expires_at   timestamptz NOT NULL,
  completed_at timestamptz,
  created_at   timestamptz NOT NULL DEFAULT now()
);
SELECT platform.enable_tenant_rls('closer.meta_sessions');
CREATE INDEX meta_sessions_tenant_idx ON closer.meta_sessions (tenant_id, created_at DESC);
COMMENT ON TABLE closer.meta_sessions IS 'Meta connect consent sessions (state hashed, single use, 15 minutes).';

-- ---------------------------------------------------------------------------------------------
-- Logins: a Facebook Login for Business grant (user / system user token) or a WhatsApp business token.
-- ---------------------------------------------------------------------------------------------
CREATE TABLE closer.meta_logins (
  id                     uuid PRIMARY KEY,
  tenant_id              uuid NOT NULL REFERENCES platform.tenants(id),
  kind                   text NOT NULL CHECK (kind IN ('facebook','whatsapp')),
  external_id            text NOT NULL CHECK (length(external_id) BETWEEN 1 AND 128), -- Meta user / system user id; WABA id
  name                   text NOT NULL DEFAULT '' CHECK (length(name) <= 200),
  business_id            text NOT NULL DEFAULT '' CHECK (length(business_id) <= 64),
  mode                   text NOT NULL CHECK (mode IN ('simulator','live')),
  sealed_token           text NOT NULL DEFAULT '',  -- vault, purpose closer:meta_login:<id>:token
  token_hint             text NOT NULL DEFAULT '',
  key_id                 text NOT NULL DEFAULT '',
  token_type             text NOT NULL DEFAULT '' CHECK (length(token_type) <= 40),
  scopes                 text[] NOT NULL DEFAULT '{}',
  expires_at             timestamptz,              -- NULL = never expires
  data_access_expires_at timestamptz,
  status                 text NOT NULL DEFAULT 'active' CHECK (status IN ('active','reauth_required','disconnected')),
  last_checked_at        timestamptz,
  last_error             text NOT NULL DEFAULT '' CHECK (length(last_error) <= 500),
  created_by             text NOT NULL DEFAULT '' CHECK (length(created_by) <= 200),
  created_at             timestamptz NOT NULL DEFAULT now(),
  updated_at             timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, kind, external_id)
);
SELECT platform.enable_tenant_rls('closer.meta_logins');
CREATE TRIGGER meta_logins_touch BEFORE UPDATE ON closer.meta_logins
  FOR EACH ROW EXECUTE FUNCTION platform.touch_updated_at();
COMMENT ON TABLE closer.meta_logins IS 'Meta logins of one-click connect; the token is vault-sealed and never returned.';

-- ---------------------------------------------------------------------------------------------
-- Assets: a connected Page (messenger), Instagram account (instagram) or WhatsApp number (whatsapp), with the
-- sealed token closer sends with (page token; the linked page's token for Instagram; the business token for
-- WhatsApp), the webhook subscription state and the WhatsApp registration state.
-- ---------------------------------------------------------------------------------------------
CREATE TABLE closer.meta_assets (
  id                      uuid PRIMARY KEY,
  tenant_id               uuid NOT NULL REFERENCES platform.tenants(id),
  login_id                uuid NOT NULL REFERENCES closer.meta_logins(id),
  channel_account_id      uuid REFERENCES closer.channel_accounts(id),
  channel                 text NOT NULL CHECK (channel IN ('messenger','instagram','whatsapp')),
  account_id              text NOT NULL CHECK (length(account_id) BETWEEN 1 AND 128),
  parent_id               text NOT NULL DEFAULT '' CHECK (length(parent_id) <= 128), -- the page of an IG account; the WABA of a number
  name                    text NOT NULL DEFAULT '' CHECK (length(name) <= 200),
  info                    jsonb NOT NULL DEFAULT '{}'::jsonb, -- non-secret display data (username, display number, dataset id)
  sealed_token            text NOT NULL DEFAULT '',            -- vault, purpose closer:meta_asset:<id>:token
  token_hint              text NOT NULL DEFAULT '',
  key_id                  text NOT NULL DEFAULT '',
  token_expires_at        timestamptz,
  token_valid             boolean NOT NULL DEFAULT true,
  token_checked_at        timestamptz,
  subscribed_fields       text[] NOT NULL DEFAULT '{}',
  subscription_state      text NOT NULL DEFAULT 'unknown'
                          CHECK (subscription_state IN ('unknown','subscribed','partial','failed','unsubscribed')),
  subscription_checked_at timestamptz,
  registration_state      text NOT NULL DEFAULT 'not_applicable'
                          CHECK (registration_state IN ('not_applicable','pending','registered','failed','expired')),
  signup_at               timestamptz,                         -- WhatsApp: Embedded Signup completed (14-day window)
  registered_at           timestamptz,
  sealed_pin              text NOT NULL DEFAULT '',            -- WhatsApp two-step PIN owletly chose (vault)
  status                  text NOT NULL DEFAULT 'active' CHECK (status IN ('active','reauth_required','disconnected')),
  last_error              text NOT NULL DEFAULT '' CHECK (length(last_error) <= 500),
  next_check_at           timestamptz,
  created_at              timestamptz NOT NULL DEFAULT now(),
  updated_at              timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, channel, account_id)
);
SELECT platform.enable_tenant_rls('closer.meta_assets');
CREATE TRIGGER meta_assets_touch BEFORE UPDATE ON closer.meta_assets
  FOR EACH ROW EXECUTE FUNCTION platform.touch_updated_at();
CREATE INDEX meta_assets_login_idx ON closer.meta_assets (tenant_id, login_id);
CREATE INDEX meta_assets_due_idx ON closer.meta_assets (next_check_at) WHERE status <> 'disconnected';
COMMENT ON TABLE closer.meta_assets IS 'Pages / Instagram accounts / WhatsApp numbers connected with one click; tokens vault-sealed.';

-- ---------------------------------------------------------------------------------------------
-- Conversions API events (no customer data stored: user data is hashed from the order at send time).
-- ---------------------------------------------------------------------------------------------
CREATE TABLE closer.capi_events (
  id                uuid PRIMARY KEY,
  tenant_id         uuid NOT NULL REFERENCES platform.tenants(id),
  event_id          text NOT NULL CHECK (length(event_id) BETWEEN 1 AND 200), -- Meta deduplication key
  event_name        text NOT NULL CHECK (event_name IN ('Purchase','InitiateCheckout','LeadSubmitted','Lead')),
  event_time        timestamptz NOT NULL,
  order_id          uuid,
  conversation_id   uuid,
  action_source     text NOT NULL DEFAULT '' CHECK (length(action_source) <= 40),
  messaging_channel text NOT NULL DEFAULT '' CHECK (length(messaging_channel) <= 20),
  dataset_id        text NOT NULL DEFAULT '' CHECK (length(dataset_id) <= 40),
  value_minor       bigint,
  currency          text NOT NULL DEFAULT '' CHECK (currency = '' OR currency ~ '^[A-Z]{3}$'),
  status            text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','sent','failed','skipped')),
  reason            text NOT NULL DEFAULT '' CHECK (length(reason) <= 500),
  attempts          int NOT NULL DEFAULT 0,
  last_attempt_at   timestamptz,
  test_event_code   boolean NOT NULL DEFAULT false,            -- sent with a test_event_code (dev)
  sent_at           timestamptz,
  created_at        timestamptz NOT NULL DEFAULT now(),
  updated_at        timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, event_id)
);
SELECT platform.enable_tenant_rls('closer.capi_events');
CREATE TRIGGER capi_events_touch BEFORE UPDATE ON closer.capi_events
  FOR EACH ROW EXECUTE FUNCTION platform.touch_updated_at();
CREATE INDEX capi_events_status_idx ON closer.capi_events (tenant_id, status, created_at DESC);
CREATE INDEX capi_events_order_idx ON closer.capi_events (tenant_id, order_id) WHERE order_id IS NOT NULL;
COMMENT ON TABLE closer.capi_events IS 'Conversions API events closer sent or will send (no customer data).';

-- ---------------------------------------------------------------------------------------------
-- SECURITY DEFINER helpers (ids and counters only).
-- ---------------------------------------------------------------------------------------------

-- The TEST consent page carries only the state: find its session's tenant (open, unexpired sessions only).
CREATE FUNCTION closer.meta_session_route(p_state_hash text, p_now timestamptz)
RETURNS uuid
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT tenant_id FROM closer.meta_sessions
   WHERE state_hash = p_state_hash AND completed_at IS NULL AND expires_at > p_now
$$;

-- Tenants whose Meta assets are due for a health check (the hourly sweep).
CREATE FUNCTION closer.meta_due_tenants(p_now timestamptz, p_limit int)
RETURNS TABLE (tenant_id uuid, due bigint)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT a.tenant_id, count(*) FROM closer.meta_assets a
   WHERE a.status <> 'disconnected' AND (a.next_check_at IS NULL OR a.next_check_at <= p_now)
   GROUP BY a.tenant_id ORDER BY min(coalesce(a.next_check_at, '-infinity'::timestamptz)) LIMIT p_limit
$$;

-- Health of Meta connect and the Conversions API across tenants (ops).
CREATE FUNCTION closer.meta_health(p_now timestamptz)
RETURNS TABLE (tenant_id uuid, assets bigint, invalid_tokens bigint, expiring_7d bigint, subscription_problems bigint,
               registration_pending bigint, registration_overdue bigint, capi_failed_24h bigint, capi_sent_24h bigint)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  WITH a AS (
    SELECT tenant_id,
           count(*) AS assets,
           count(*) FILTER (WHERE NOT token_valid OR status = 'reauth_required') AS invalid_tokens,
           count(*) FILTER (WHERE token_expires_at IS NOT NULL AND token_expires_at < p_now + interval '7 days') AS expiring_7d,
           count(*) FILTER (WHERE subscription_state IN ('failed','partial','unsubscribed')) AS subscription_problems,
           count(*) FILTER (WHERE registration_state IN ('pending','failed')) AS registration_pending,
           count(*) FILTER (WHERE registration_state IN ('pending','failed') AND signup_at < p_now - interval '12 days') AS registration_overdue
      FROM closer.meta_assets WHERE status <> 'disconnected' GROUP BY tenant_id
  ), c AS (
    SELECT tenant_id,
           count(*) FILTER (WHERE status = 'failed') AS failed,
           count(*) FILTER (WHERE status = 'sent') AS sent
      FROM closer.capi_events WHERE coalesce(last_attempt_at, created_at) > p_now - interval '24 hours' GROUP BY tenant_id
  )
  SELECT coalesce(a.tenant_id, c.tenant_id), coalesce(a.assets, 0), coalesce(a.invalid_tokens, 0), coalesce(a.expiring_7d, 0),
         coalesce(a.subscription_problems, 0), coalesce(a.registration_pending, 0), coalesce(a.registration_overdue, 0),
         coalesce(c.failed, 0), coalesce(c.sent, 0)
    FROM a FULL OUTER JOIN c ON a.tenant_id = c.tenant_id
   ORDER BY 1 LIMIT 500
$$;

REVOKE ALL ON FUNCTION closer.meta_session_route(text, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION closer.meta_due_tenants(timestamptz, int) FROM PUBLIC;
REVOKE ALL ON FUNCTION closer.meta_health(timestamptz) FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA closer).
