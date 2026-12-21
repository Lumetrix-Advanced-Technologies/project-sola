-- owletly connect (ADR-0025, D-739..D-746): connections to stores, marketplaces and catalogs, sealed credentials,
-- listing links, sync cursors, the webhook inbox, sync runs, oversell alerts, imported order links and payouts.
-- Conventions: tenant_id first after id, FORCED RLS through platform.enable_tenant_rls, money = bigint minor units,
-- quantities numeric(18,4), enums as text + CHECK, no FKs to other modules' schemas (D-048).
-- Migration numbers 0002_* (open platform: outbound webhooks, MCP) and 0003_* (Meta connect) are RESERVED for the
-- engineers who own those parts; this module's own next migration is 0004_*.
CREATE SCHEMA IF NOT EXISTS connect;

-- owletly's own app credentials at each platform (operators set them with the action connect.set_app_credentials).
-- Global (not tenant data): no tenant_id. Secrets are sealed by platform/vault (tenant uuid.Nil, purpose
-- "connect:app:<platform>:<field>") and never returned.
CREATE TABLE connect.app_credentials (
  platform               text PRIMARY KEY CHECK (platform ~ '^[a-z][a-z0-9_]{1,40}$'),
  client_id              text NOT NULL DEFAULT '' CHECK (length(client_id) <= 300),
  sealed_client_secret   text NOT NULL DEFAULT '',
  sealed_webhook_secret  text NOT NULL DEFAULT '',
  client_secret_hint     text NOT NULL DEFAULT '',
  api_version            text NOT NULL DEFAULT '' CHECK (length(api_version) <= 40),
  updated_by             text NOT NULL DEFAULT '',
  updated_at             timestamptz NOT NULL
);
COMMENT ON TABLE connect.app_credentials IS 'owletly''s app at each platform (client id, sealed secrets); global, operator-managed';

CREATE TABLE connect.connections (
  id                     uuid PRIMARY KEY,
  tenant_id              uuid NOT NULL REFERENCES platform.tenants(id),
  platform               text NOT NULL CHECK (platform ~ '^[a-z][a-z0-9_]{1,40}$'),
  mode                   text NOT NULL CHECK (mode IN ('simulator','live')),
  status                 text NOT NULL CHECK (status IN ('active','paused','error','disconnected')),
  display_name           text NOT NULL DEFAULT '' CHECK (length(display_name) <= 120),
  external_account_id    text NOT NULL CHECK (length(external_account_id) BETWEEN 1 AND 200),
  external_account_name  text NOT NULL DEFAULT '',
  shop_domain            text NOT NULL DEFAULT '',
  currency               char(3),
  capabilities           text[] NOT NULL DEFAULT '{}',
  settings               jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(settings) = 'object'),
  clearing_account_code  text NOT NULL DEFAULT '',
  api_version            text NOT NULL DEFAULT '',
  pause_reason           text NOT NULL DEFAULT '',
  ops_killed             boolean NOT NULL DEFAULT false, -- per-connection kill switch (ops): sync stops, cursors kept
  ops_killed_reason      text NOT NULL DEFAULT '',
  last_success_at        timestamptz,
  last_error_code        text NOT NULL DEFAULT '',
  last_error             text NOT NULL DEFAULT '',
  last_error_at          timestamptz,
  consecutive_failures   int NOT NULL DEFAULT 0 CHECK (consecutive_failures >= 0),
  rate_limited_until     timestamptz,
  next_orders_poll_at    timestamptz,
  next_payouts_poll_at   timestamptz,
  next_reconcile_at      timestamptz,
  connected_by           text NOT NULL DEFAULT '',
  connected_at           timestamptz NOT NULL,
  disconnected_at        timestamptz,
  created_at             timestamptz NOT NULL,
  updated_at             timestamptz NOT NULL,
  version                int NOT NULL DEFAULT 1 CHECK (version >= 1)
);
-- one live connection per channel account across owletly (webhooks route by platform + account)
CREATE UNIQUE INDEX connections_account_uidx ON connect.connections (platform, external_account_id) WHERE status <> 'disconnected';
CREATE INDEX connections_tenant_idx ON connect.connections (tenant_id, created_at DESC);
SELECT platform.enable_tenant_rls('connect.connections');

-- Sealed credentials of a connection (vault: tenant + purpose "connect:<connection id>:<field>"). Deleted on disconnect.
CREATE TABLE connect.credentials (
  id                uuid PRIMARY KEY,
  tenant_id         uuid NOT NULL REFERENCES platform.tenants(id),
  connection_id     uuid NOT NULL REFERENCES connect.connections(id),
  sealed_access     text NOT NULL,
  sealed_refresh    text NOT NULL DEFAULT '',
  sealed_extra      text NOT NULL DEFAULT '',
  token_hint        text NOT NULL DEFAULT '',
  key_id            text NOT NULL,
  scopes            text[] NOT NULL DEFAULT '{}',
  expires_at        timestamptz,
  refreshed_at      timestamptz,
  created_at        timestamptz NOT NULL,
  updated_at        timestamptz NOT NULL,
  UNIQUE (tenant_id, connection_id)
);
SELECT platform.enable_tenant_rls('connect.credentials');

-- Pending consent round trips (OAuth state / PKCE verifier). Single use, short-lived; the state itself is never
-- stored (only its SHA-256).
CREATE TABLE connect.oauth_states (
  id                uuid PRIMARY KEY,
  tenant_id         uuid NOT NULL REFERENCES platform.tenants(id),
  platform          text NOT NULL,
  state_hash        text NOT NULL UNIQUE CHECK (state_hash ~ '^[0-9a-f]{64}$'),
  sealed_verifier   text NOT NULL DEFAULT '',
  redirect_uri      text NOT NULL,
  return_url        text NOT NULL DEFAULT '',
  shop_domain       text NOT NULL DEFAULT '',
  display_name      text NOT NULL DEFAULT '',
  settings          jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_by        text NOT NULL DEFAULT '',
  connection_id     uuid,          -- set when the callback created the connection
  expires_at        timestamptz NOT NULL,
  used_at           timestamptz,
  created_at        timestamptz NOT NULL
);
CREATE INDEX oauth_states_tenant_idx ON connect.oauth_states (tenant_id, created_at DESC);
SELECT platform.enable_tenant_rls('connect.oauth_states');

-- Channel listings / variants and their link to an owletly product (a variant or a standalone product).
CREATE TABLE connect.listing_links (
  id                    uuid PRIMARY KEY,
  tenant_id             uuid NOT NULL REFERENCES platform.tenants(id),
  connection_id         uuid NOT NULL REFERENCES connect.connections(id),
  external_listing_id   text NOT NULL,
  external_variant_id   text NOT NULL,
  inventory_item_id     text NOT NULL DEFAULT '',
  external_sku          text NOT NULL DEFAULT '',
  external_barcode      text NOT NULL DEFAULT '',
  external_title        text NOT NULL DEFAULT '',
  external_price_minor  bigint,
  currency              char(3),
  channel_status        text NOT NULL DEFAULT '',
  product_id            uuid,           -- stock product (no FK, D-048); NULL = not matched yet
  status                text NOT NULL CHECK (status IN ('linked','proposed','unmatched','ignored')),
  match_method          text NOT NULL DEFAULT '' CHECK (match_method IN ('','sku','barcode','title','manual','published','created')),
  buffer_qty            numeric(18,4) CHECK (buffer_qty >= 0),  -- NULL = the connection's default buffer
  max_qty               numeric(18,4) CHECK (max_qty >= 0),     -- NULL = no cap
  paused                boolean NOT NULL DEFAULT false,
  paused_reason         text NOT NULL DEFAULT '',
  paused_at             timestamptz,
  push_dirty            boolean NOT NULL DEFAULT false,
  dirty_since           timestamptz,
  last_pushed_qty       numeric(18,4),
  last_pushed_at        timestamptz,
  last_push_error       text NOT NULL DEFAULT '',
  push_failures         int NOT NULL DEFAULT 0,
  created_at            timestamptz NOT NULL,
  updated_at            timestamptz NOT NULL,
  UNIQUE (tenant_id, connection_id, external_variant_id),
  CHECK (status <> 'linked' OR product_id IS NOT NULL)
);
CREATE INDEX listing_links_product_idx ON connect.listing_links (tenant_id, product_id) WHERE product_id IS NOT NULL;
CREATE INDEX listing_links_dirty_idx ON connect.listing_links (tenant_id, connection_id) WHERE push_dirty;
CREATE INDEX listing_links_status_idx ON connect.listing_links (tenant_id, connection_id, status);
SELECT platform.enable_tenant_rls('connect.listing_links');

CREATE TABLE connect.sync_cursors (
  id              uuid PRIMARY KEY,
  tenant_id       uuid NOT NULL REFERENCES platform.tenants(id),
  connection_id   uuid NOT NULL REFERENCES connect.connections(id),
  stream          text NOT NULL CHECK (stream IN ('orders','payouts','catalog')),
  cursor          text NOT NULL DEFAULT '',
  updated_at      timestamptz NOT NULL,
  UNIQUE (tenant_id, connection_id, stream)
);
SELECT platform.enable_tenant_rls('connect.sync_cursors');

-- Channel orders seen by connect and the sales order they became (no buyer PII here).
CREATE TABLE connect.order_links (
  id                    uuid PRIMARY KEY,
  tenant_id             uuid NOT NULL REFERENCES platform.tenants(id),
  connection_id         uuid NOT NULL REFERENCES connect.connections(id),
  external_order_id     text NOT NULL,
  external_number       text NOT NULL DEFAULT '',
  order_id              uuid,           -- sales order (no FK); NULL while the import fails
  state                 text NOT NULL CHECK (state IN ('imported','failed','skipped')),
  external_status       text NOT NULL DEFAULT '',
  payment_status        text NOT NULL DEFAULT '',
  platform_collected    boolean NOT NULL DEFAULT false,
  fulfilled_by_channel  boolean NOT NULL DEFAULT false,
  total_minor           bigint NOT NULL DEFAULT 0,
  currency              char(3),
  payment_recorded      boolean NOT NULL DEFAULT false,
  fulfillment_pushed_at timestamptz,
  import_error          text NOT NULL DEFAULT '',
  attempts              int NOT NULL DEFAULT 0,
  placed_at             timestamptz,
  last_synced_at        timestamptz NOT NULL,
  created_at            timestamptz NOT NULL,
  updated_at            timestamptz NOT NULL,
  UNIQUE (tenant_id, connection_id, external_order_id)
);
CREATE INDEX order_links_order_idx ON connect.order_links (tenant_id, order_id) WHERE order_id IS NOT NULL;
CREATE INDEX order_links_failed_idx ON connect.order_links (tenant_id, connection_id) WHERE state = 'failed';
SELECT platform.enable_tenant_rls('connect.order_links');

-- Webhook inbox: idempotent per platform event id; the raw body is kept only until processed (then NULL).
CREATE TABLE connect.webhook_inbox (
  id              uuid PRIMARY KEY,
  tenant_id       uuid NOT NULL REFERENCES platform.tenants(id),
  connection_id   uuid NOT NULL REFERENCES connect.connections(id),
  platform        text NOT NULL,
  event_id        text NOT NULL CHECK (length(event_id) BETWEEN 1 AND 255),
  topic           text NOT NULL,
  object_id       text NOT NULL DEFAULT '',
  payload_digest  text NOT NULL,
  body            bytea,
  status          text NOT NULL CHECK (status IN ('received','processed','ignored','failed','dead')),
  attempts        int NOT NULL DEFAULT 0,
  error           text NOT NULL DEFAULT '',
  received_at     timestamptz NOT NULL,
  processed_at    timestamptz,
  UNIQUE (tenant_id, connection_id, event_id)
);
CREATE INDEX webhook_inbox_status_idx ON connect.webhook_inbox (tenant_id, status, received_at);
SELECT platform.enable_tenant_rls('connect.webhook_inbox');

CREATE TABLE connect.sync_runs (
  id              uuid PRIMARY KEY,
  tenant_id       uuid NOT NULL REFERENCES platform.tenants(id),
  connection_id   uuid NOT NULL REFERENCES connect.connections(id),
  kind            text NOT NULL CHECK (kind IN ('orders_pull','inventory_push','catalog_pull','catalog_push','payouts_pull',
                    'webhook','fulfillment_push','token_refresh','resync')),
  trigger         text NOT NULL CHECK (trigger IN ('schedule','webhook','event','manual','ops','connect')),
  status          text NOT NULL CHECK (status IN ('running','succeeded','partial','failed','rate_limited','skipped')),
  items_ok        int NOT NULL DEFAULT 0,
  items_failed    int NOT NULL DEFAULT 0,
  error_code      text NOT NULL DEFAULT '',
  error           text NOT NULL DEFAULT '',
  detail          jsonb NOT NULL DEFAULT '{}'::jsonb,
  started_at      timestamptz NOT NULL,
  finished_at     timestamptz
);
CREATE INDEX sync_runs_conn_idx ON connect.sync_runs (tenant_id, connection_id, started_at DESC);
SELECT platform.enable_tenant_rls('connect.sync_runs');

CREATE TABLE connect.oversell_alerts (
  id              uuid PRIMARY KEY,
  tenant_id       uuid NOT NULL REFERENCES platform.tenants(id),
  product_id      uuid NOT NULL,
  connection_id   uuid,
  order_id        uuid,
  source          text NOT NULL CHECK (source IN ('import','push')),
  detail          text NOT NULL DEFAULT '',
  links_paused    int NOT NULL DEFAULT 0,
  status          text NOT NULL CHECK (status IN ('open','resolved')),
  created_at      timestamptz NOT NULL,
  resolved_at     timestamptz,
  resolved_by     text NOT NULL DEFAULT ''
);
CREATE INDEX oversell_alerts_open_idx ON connect.oversell_alerts (tenant_id, status, created_at DESC);
SELECT platform.enable_tenant_rls('connect.oversell_alerts');

-- Channel payouts and their books posting (Dr bank / fees / shipping / refunds, Cr the connection's clearing account).
CREATE TABLE connect.payouts (
  id                  uuid PRIMARY KEY,
  tenant_id           uuid NOT NULL REFERENCES platform.tenants(id),
  connection_id       uuid NOT NULL REFERENCES connect.connections(id),
  external_payout_id  text NOT NULL,
  status              text NOT NULL,
  currency            char(3) NOT NULL,
  gross_minor         bigint NOT NULL CHECK (gross_minor >= 0),
  fees_minor          bigint NOT NULL CHECK (fees_minor >= 0),
  shipping_minor      bigint NOT NULL CHECK (shipping_minor >= 0),
  refunds_minor       bigint NOT NULL CHECK (refunds_minor >= 0),
  adjustments_minor   bigint NOT NULL DEFAULT 0,
  net_minor           bigint NOT NULL,
  paid_at             timestamptz,
  posting_status      text NOT NULL CHECK (posting_status IN ('pending','posted','failed')),
  posting_error       text NOT NULL DEFAULT '',
  journal_entry_id    uuid,
  created_at          timestamptz NOT NULL,
  updated_at          timestamptz NOT NULL,
  UNIQUE (tenant_id, connection_id, external_payout_id),
  CHECK (net_minor = gross_minor - fees_minor - shipping_minor - refunds_minor + adjustments_minor)
);
SELECT platform.enable_tenant_rls('connect.payouts');

-- ---------------------------------------------------------------------------------------------
-- SECURITY DEFINER routing (webhooks and the OAuth callback arrive without a tenant; workers sweep across
-- tenants). Only ids and counters leave these functions, never row data.
-- ---------------------------------------------------------------------------------------------

-- The connection a platform account belongs to (webhook routing).
CREATE FUNCTION connect.route_account(p_platform text, p_account text)
RETURNS TABLE (tenant_id uuid, connection_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT c.tenant_id, c.id FROM connect.connections c
   WHERE c.platform = p_platform AND c.external_account_id = p_account AND c.status <> 'disconnected'
   LIMIT 1
$$;

-- The tenant of a pending consent (OAuth callback routing by the SHA-256 of the state).
CREATE FUNCTION connect.route_state(p_state_hash text)
RETURNS uuid
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT tenant_id FROM connect.oauth_states WHERE state_hash = p_state_hash
$$;

-- Connections with work for a periodic sweep:
--   orders     orders pull due        payouts   payouts pull due     reconcile  inventory reconcile due
--   refresh    token expiring before p_cutoff                         prune      any connection (retention sweeps)
--   simulator  simulator connections (auto orders)
CREATE FUNCTION connect.due_connections(p_kind text, p_now timestamptz, p_cutoff timestamptz, p_limit int)
RETURNS TABLE (tenant_id uuid, connection_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT c.tenant_id, c.id FROM connect.connections c
   WHERE c.status IN ('active','error') AND NOT c.ops_killed
     AND (c.rate_limited_until IS NULL OR c.rate_limited_until <= p_now OR p_kind IN ('refresh','prune'))
     AND CASE p_kind
           WHEN 'orders'    THEN c.status = 'active' AND coalesce(c.next_orders_poll_at, p_now) <= p_now
           WHEN 'payouts'   THEN c.status = 'active' AND coalesce(c.next_payouts_poll_at, p_now) <= p_now
           WHEN 'reconcile' THEN c.status = 'active' AND coalesce(c.next_reconcile_at, p_now) <= p_now
           WHEN 'refresh'   THEN EXISTS (SELECT 1 FROM connect.credentials k WHERE k.connection_id = c.id
                                  AND k.expires_at IS NOT NULL AND k.expires_at <= p_cutoff AND k.sealed_refresh <> '')
           WHEN 'simulator' THEN c.mode = 'simulator' AND c.status = 'active'
           WHEN 'prune'     THEN true
           ELSE false
         END
   ORDER BY c.id
   LIMIT greatest(1, least(p_limit, 5000))
$$;

-- Health for ops: one row per live connection (ids, platform and counters only).
CREATE FUNCTION connect.health_rows(p_now timestamptz, p_limit int)
RETURNS TABLE (tenant_id uuid, connection_id uuid, platform text, mode text, status text, ops_killed boolean,
               last_success_at timestamptz, last_error_code text, consecutive_failures int, rate_limited_until timestamptz,
               runs_24h bigint, failed_24h bigint, dead_webhooks bigint, dirty_links bigint, open_alerts bigint)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT c.tenant_id, c.id, c.platform, c.mode, c.status, c.ops_killed, c.last_success_at, c.last_error_code,
         c.consecutive_failures, c.rate_limited_until,
         (SELECT count(*) FROM connect.sync_runs r WHERE r.connection_id = c.id AND r.started_at > p_now - interval '24 hours'),
         (SELECT count(*) FROM connect.sync_runs r WHERE r.connection_id = c.id AND r.started_at > p_now - interval '24 hours'
            AND r.status = 'failed'),
         (SELECT count(*) FROM connect.webhook_inbox w WHERE w.connection_id = c.id AND w.status = 'dead'),
         (SELECT count(*) FROM connect.listing_links l WHERE l.connection_id = c.id AND l.push_dirty),
         (SELECT count(*) FROM connect.oversell_alerts a WHERE a.connection_id = c.id AND a.status = 'open')
    FROM connect.connections c
   WHERE c.status <> 'disconnected'
   ORDER BY (c.status = 'error') DESC, c.consecutive_failures DESC, c.id
   LIMIT greatest(1, least(p_limit, 500))
$$;

REVOKE ALL ON FUNCTION connect.route_account(text, text) FROM PUBLIC;
REVOKE ALL ON FUNCTION connect.route_state(text) FROM PUBLIC;
REVOKE ALL ON FUNCTION connect.due_connections(text, timestamptz, timestamptz, int) FROM PUBLIC;
REVOKE ALL ON FUNCTION connect.health_rows(timestamptz, int) FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA connect).
