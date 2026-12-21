-- owletly connect 0002 — the open platform (ADR-0025 §5-§6): outbound webhooks (endpoints + deliveries) and the AI
-- listing writer's drafts. The MCP server keeps no tables (stateless, audited through platform.audit_log).
-- Conventions: tenant_id first after id, FORCED RLS through platform.enable_tenant_rls, enums as text + CHECK.
-- Applied after 0004 on databases that already had it (the runner applies every missing version).

-- An owner's HTTPS endpoint subscribed to event types. The signing secret is sealed by platform/vault (purpose
-- "connect:webhook_endpoint:<id>:secret", bound to the tenant), shown once at creation / rotation, never returned again.
CREATE TABLE connect.webhook_endpoints (
  id                    uuid PRIMARY KEY,
  tenant_id             uuid NOT NULL REFERENCES platform.tenants(id),
  url                   text NOT NULL CHECK (length(url) BETWEEN 8 AND 500),
  description           text NOT NULL DEFAULT '' CHECK (length(description) <= 200),
  event_types           text[] NOT NULL CHECK (cardinality(event_types) BETWEEN 1 AND 100),
  sealed_secret         text NOT NULL,
  secret_hint           text NOT NULL DEFAULT '',
  -- after a rotation the previous secret keeps signing (a second v1) until it expires, so receivers can switch over
  sealed_previous_secret     text NOT NULL DEFAULT '',
  previous_secret_expires_at timestamptz,
  status                text NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
  disabled_reason       text NOT NULL DEFAULT '' CHECK (disabled_reason IN ('', 'owner', 'failures', 'ops')),
  disabled_at           timestamptz,
  consecutive_failures  int NOT NULL DEFAULT 0 CHECK (consecutive_failures >= 0),
  failing_since         timestamptz,
  last_success_at       timestamptz,
  last_failure_at       timestamptz,
  last_error            text NOT NULL DEFAULT '' CHECK (length(last_error) <= 300),
  created_by            text NOT NULL DEFAULT '',
  created_at            timestamptz NOT NULL,
  updated_at            timestamptz NOT NULL,
  version               int NOT NULL DEFAULT 1 CHECK (version >= 1)
);
CREATE INDEX webhook_endpoints_tenant_idx ON connect.webhook_endpoints (tenant_id, created_at DESC);
CREATE INDEX webhook_endpoints_types_idx ON connect.webhook_endpoints USING gin (event_types) WHERE status = 'active';
SELECT platform.enable_tenant_rls('connect.webhook_endpoints');
COMMENT ON TABLE connect.webhook_endpoints IS 'Outbound webhook subscriptions of a workspace (open platform); secrets sealed';

-- One delivery of one event to one endpoint (the delivery log). The payload is the minimised projection
-- (ids, statuses, amounts: no phones, addresses or names); X-Owletly-Event-Id is event_id (stable across retries and
-- replays, so receivers dedupe on it). A replay is a new row pointing at the original.
CREATE TABLE connect.webhook_deliveries (
  id                uuid PRIMARY KEY,
  tenant_id         uuid NOT NULL REFERENCES platform.tenants(id),
  endpoint_id       uuid NOT NULL REFERENCES connect.webhook_endpoints(id) ON DELETE CASCADE,
  event_id          uuid NOT NULL,
  event_type        text NOT NULL CHECK (length(event_type) BETWEEN 3 AND 120),
  occurred_at       timestamptz NOT NULL,
  payload           jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'),
  status            text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','succeeded','failed','cancelled')),
  attempts          int NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  next_attempt_at   timestamptz,
  last_attempt_at   timestamptz,
  response_status   int,
  response_ms       int,
  last_error        text NOT NULL DEFAULT '' CHECK (length(last_error) <= 300),
  attempt_log       jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(attempt_log) = 'array'),
  replay_of         uuid REFERENCES connect.webhook_deliveries(id) ON DELETE SET NULL,
  trigger           text NOT NULL DEFAULT 'event' CHECK (trigger IN ('event','replay','test')),
  created_by        text NOT NULL DEFAULT '',
  delivered_at      timestamptz,
  created_at        timestamptz NOT NULL,
  updated_at        timestamptz NOT NULL
);
-- the fan-out is idempotent per (endpoint, event): a redelivered domain event never makes a second delivery
CREATE UNIQUE INDEX webhook_deliveries_event_uidx ON connect.webhook_deliveries (endpoint_id, event_id) WHERE trigger = 'event';
CREATE INDEX webhook_deliveries_endpoint_idx ON connect.webhook_deliveries (endpoint_id, created_at DESC, id DESC);
CREATE INDEX webhook_deliveries_tenant_idx ON connect.webhook_deliveries (tenant_id, created_at DESC);
SELECT platform.enable_tenant_rls('connect.webhook_deliveries');
COMMENT ON TABLE connect.webhook_deliveries IS 'Outbound webhook delivery log (minimised payloads), pruned by connect.op_sweep';

-- AI listing writer drafts: one owletly product (template) x one connection x one language. The owner edits and
-- approves one draft per (connection, product); publishing goes through connect's publish path, which applies the
-- approved draft. Drafts hold catalog copy only (no buyer data).
CREATE TABLE connect.listing_drafts (
  id               uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL REFERENCES platform.tenants(id),
  connection_id    uuid NOT NULL REFERENCES connect.connections(id),
  platform         text NOT NULL CHECK (platform ~ '^[a-z][a-z0-9_]{1,40}$'),
  product_id       uuid NOT NULL,
  language         text NOT NULL CHECK (language IN ('en','bn')),
  status           text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','approved','published','rejected','superseded')),
  title            text NOT NULL CHECK (length(title) BETWEEN 1 AND 300),
  bullets          jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(bullets) = 'array'),
  description      text NOT NULL DEFAULT '' CHECK (length(description) <= 10000),
  category_hint    text NOT NULL DEFAULT '' CHECK (length(category_hint) <= 200),
  attributes       jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(attributes) = 'object'),
  warnings         jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(warnings) = 'array'),
  provider         text NOT NULL DEFAULT '',
  model            text NOT NULL DEFAULT '',
  fallback_reason  text NOT NULL DEFAULT '',
  source_hash      text NOT NULL DEFAULT '',
  edited           boolean NOT NULL DEFAULT false,
  created_by       text NOT NULL DEFAULT '',
  approved_by      text NOT NULL DEFAULT '',
  approved_at      timestamptz,
  published_at     timestamptz,
  publish_error    text NOT NULL DEFAULT '' CHECK (length(publish_error) <= 300),
  created_at       timestamptz NOT NULL,
  updated_at       timestamptz NOT NULL,
  version          int NOT NULL DEFAULT 1 CHECK (version >= 1)
);
-- at most one approved-or-published draft per listing (connection, product)
CREATE UNIQUE INDEX listing_drafts_current_uidx ON connect.listing_drafts (connection_id, product_id) WHERE status IN ('approved','published');
CREATE INDEX listing_drafts_product_idx ON connect.listing_drafts (tenant_id, product_id, created_at DESC);
CREATE INDEX listing_drafts_platform_idx ON connect.listing_drafts (platform, product_id) WHERE status IN ('approved','published');
SELECT platform.enable_tenant_rls('connect.listing_drafts');
COMMENT ON TABLE connect.listing_drafts IS 'AI listing writer drafts (owner-reviewed channel copy per connection x product x language)';

-- Cross-tenant sweeps of the open platform (ids only; the work itself runs in tenant transactions under RLS).
-- due: pending deliveries whose next attempt is overdue (their job was lost or dead-lettered): re-enqueued.
CREATE FUNCTION connect.due_webhook_deliveries(p_before timestamptz, p_limit int)
RETURNS TABLE (tenant_id uuid, delivery_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT d.tenant_id, d.id FROM connect.webhook_deliveries d
   WHERE d.status = 'pending' AND d.next_attempt_at IS NOT NULL AND d.next_attempt_at <= p_before
   ORDER BY d.next_attempt_at
   LIMIT greatest(1, least(p_limit, 5000))
$$;

-- tenants holding delivery log rows older than p_before (retention sweep).
CREATE FUNCTION connect.webhook_delivery_tenants(p_before timestamptz, p_limit int)
RETURNS TABLE (tenant_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT DISTINCT d.tenant_id FROM connect.webhook_deliveries d WHERE d.created_at < p_before
   LIMIT greatest(1, least(p_limit, 5000))
$$;

-- endpoints whose sealed secrets are not under the current vault key (connect.rewrap_secrets).
CREATE FUNCTION connect.webhook_secrets_to_rewrap(p_key_prefix text, p_limit int)
RETURNS TABLE (tenant_id uuid, endpoint_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT e.tenant_id, e.id FROM connect.webhook_endpoints e
   WHERE NOT starts_with(e.sealed_secret, p_key_prefix)
      OR (e.sealed_previous_secret <> '' AND NOT starts_with(e.sealed_previous_secret, p_key_prefix))
   ORDER BY e.id
   LIMIT greatest(1, least(p_limit, 5000))
$$;

REVOKE ALL ON FUNCTION connect.due_webhook_deliveries(timestamptz, int) FROM PUBLIC;
REVOKE ALL ON FUNCTION connect.webhook_delivery_tenants(timestamptz, int) FROM PUBLIC;
REVOKE ALL ON FUNCTION connect.webhook_secrets_to_rewrap(text, int) FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA connect).
