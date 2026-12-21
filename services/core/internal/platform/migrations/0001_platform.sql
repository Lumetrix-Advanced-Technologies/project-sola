-- Platform schema (contract §5). Owned by Platform. Forward-only.
-- Runs as the database owner (superuser in dev). The migration runner grants
-- the runtime role owletly_app afterwards (see internal/platform/migrate).

CREATE EXTENSION IF NOT EXISTS pgcrypto;
CREATE EXTENSION IF NOT EXISTS citext;
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE EXTENSION IF NOT EXISTS vector;

CREATE SCHEMA IF NOT EXISTS platform;

-- ---------------------------------------------------------------------------
-- Tenant isolation helper.
--
-- Usage in a module migration (after creating a table whose first column after
-- id is tenant_id uuid NOT NULL):
--     SELECT platform.enable_tenant_rls('books.accounts');
--
-- NOTE: the policy uses nullif(...,'') because once app.tenant_id has been set
-- (transaction-locally) on a pooled connection, current_setting() returns ''
-- (not NULL) afterwards and ''::uuid would raise an error instead of
-- matching zero rows.
-- ---------------------------------------------------------------------------
CREATE OR REPLACE FUNCTION platform.current_tenant_id() RETURNS uuid
LANGUAGE sql STABLE AS $$
  SELECT nullif(current_setting('app.tenant_id', true), '')::uuid
$$;

CREATE OR REPLACE FUNCTION platform.enable_tenant_rls(tbl regclass) RETURNS void
LANGUAGE plpgsql AS $$
DECLARE
  has_tenant boolean;
BEGIN
  SELECT EXISTS (
    SELECT 1 FROM pg_attribute
     WHERE attrelid = tbl AND attname = 'tenant_id' AND NOT attisdropped
  ) INTO has_tenant;
  IF NOT has_tenant THEN
    RAISE EXCEPTION 'platform.enable_tenant_rls: table % has no tenant_id column', tbl;
  END IF;
  EXECUTE format('ALTER TABLE %s ENABLE ROW LEVEL SECURITY', tbl);
  EXECUTE format('ALTER TABLE %s FORCE ROW LEVEL SECURITY', tbl);
  EXECUTE format('DROP POLICY IF EXISTS tenant_isolation ON %s', tbl);
  EXECUTE format(
    'CREATE POLICY tenant_isolation ON %s '
    'USING (tenant_id = nullif(current_setting(''app.tenant_id'', true), '''')::uuid '
    '       OR current_setting(''app.bypass_rls'', true) = ''on'') '
    'WITH CHECK (tenant_id = nullif(current_setting(''app.tenant_id'', true), '''')::uuid '
    '       OR current_setting(''app.bypass_rls'', true) = ''on'')',
    tbl);
END
$$;

-- Generic updated_at trigger modules may reuse:
--   CREATE TRIGGER t_upd BEFORE UPDATE ON x.y FOR EACH ROW EXECUTE FUNCTION platform.touch_updated_at();
CREATE OR REPLACE FUNCTION platform.touch_updated_at() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  NEW.updated_at := now();
  RETURN NEW;
END
$$;

-- schema_migrations is created by the runner's bootstrap; repeated here for docs.
CREATE TABLE IF NOT EXISTS platform.schema_migrations (
  module      text        NOT NULL,
  version     int         NOT NULL,
  name        text        NOT NULL DEFAULT '',
  checksum    text        NOT NULL DEFAULT '',
  applied_at  timestamptz NOT NULL DEFAULT now(),
  duration_ms int         NOT NULL DEFAULT 0,
  PRIMARY KEY (module, version)
);

-- ---------------------------------------------------------------------------
-- Tenants & module control plane
-- ---------------------------------------------------------------------------
CREATE TABLE platform.tenants (
  id         uuid PRIMARY KEY,
  slug       citext NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9][a-z0-9-]{1,62}$'),
  name       text   NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
  status     text   NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'suspended', 'archived')),
  country    char(2) NOT NULL DEFAULT 'BD',
  currency   char(3) NOT NULL DEFAULT 'BDT',
  timezone   text   NOT NULL DEFAULT 'Asia/Dhaka',
  locale     text   NOT NULL DEFAULT 'bn-BD',
  plan       text   NOT NULL DEFAULT 'trial',
  metadata   jsonb  NOT NULL DEFAULT '{}'::jsonb,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE platform.tenant_modules (
  tenant_id  uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  module_id  text NOT NULL,
  enabled    boolean NOT NULL DEFAULT true,
  updated_by text NOT NULL DEFAULT '',
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, module_id)
);

CREATE TABLE platform.kill_switches (
  id         uuid PRIMARY KEY,
  module_id  text NOT NULL,
  tenant_id  uuid REFERENCES platform.tenants(id) ON DELETE CASCADE, -- NULL = global
  reason     text NOT NULL DEFAULT '',
  engaged_by text NOT NULL DEFAULT '',
  engaged_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT kill_switches_scope_uq UNIQUE NULLS NOT DISTINCT (module_id, tenant_id)
);

CREATE TABLE platform.module_settings (
  module_id  text NOT NULL,
  tenant_id  uuid REFERENCES platform.tenants(id) ON DELETE CASCADE, -- NULL = global
  data       jsonb NOT NULL DEFAULT '{}'::jsonb,
  version    int   NOT NULL DEFAULT 1,
  updated_by text  NOT NULL DEFAULT '',
  updated_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT module_settings_scope_uq UNIQUE NULLS NOT DISTINCT (module_id, tenant_id)
);

CREATE TABLE platform.feature_flags (
  key        text NOT NULL,
  tenant_id  uuid REFERENCES platform.tenants(id) ON DELETE CASCADE, -- NULL = global
  enabled    boolean NOT NULL,
  updated_by text NOT NULL DEFAULT '',
  updated_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT feature_flags_scope_uq UNIQUE NULLS NOT DISTINCT (key, tenant_id)
);

-- ---------------------------------------------------------------------------
-- Events: transactional outbox + consumer inbox (idempotency, dead letters)
-- ---------------------------------------------------------------------------
CREATE TABLE platform.outbox (
  id              uuid PRIMARY KEY, -- = event id
  tenant_id       uuid,             -- NULL for platform-wide events
  type            text NOT NULL,
  source          text NOT NULL,
  subject         text NOT NULL DEFAULT '',
  version         int  NOT NULL DEFAULT 1,
  correlation_id  text NOT NULL DEFAULT '',
  causation_id    text NOT NULL DEFAULT '',
  data            jsonb NOT NULL DEFAULT '{}'::jsonb,
  occurred_at     timestamptz NOT NULL,
  created_at      timestamptz NOT NULL DEFAULT now(),
  next_attempt_at timestamptz NOT NULL,
  published_at    timestamptz,
  attempts        int  NOT NULL DEFAULT 0,
  last_error      text
);
CREATE INDEX outbox_pending_idx   ON platform.outbox (next_attempt_at, id) WHERE published_at IS NULL;
CREATE INDEX outbox_published_idx ON platform.outbox (published_at) WHERE published_at IS NOT NULL;
CREATE INDEX outbox_type_idx      ON platform.outbox (type, occurred_at DESC);

CREATE TABLE platform.inbox (
  consumer     text NOT NULL,
  event_id     uuid NOT NULL,
  tenant_id    uuid,
  event_type   text NOT NULL,
  status       text NOT NULL CHECK (status IN ('processed', 'dead')),
  attempts     int  NOT NULL DEFAULT 1,
  last_error   text,
  processed_at timestamptz NOT NULL,
  PRIMARY KEY (consumer, event_id)
);
CREATE INDEX inbox_dead_idx ON platform.inbox (processed_at DESC) WHERE status = 'dead';

-- ---------------------------------------------------------------------------
-- Jobs: Postgres SKIP LOCKED queue (ADR: no Asynq)
-- ---------------------------------------------------------------------------
CREATE TABLE platform.jobs (
  id           uuid PRIMARY KEY,
  kind         text NOT NULL,
  tenant_id    uuid,
  payload      jsonb NOT NULL DEFAULT '{}'::jsonb,
  status       text NOT NULL DEFAULT 'pending'
               CHECK (status IN ('pending', 'running', 'done', 'failed', 'dead')),
  run_at       timestamptz NOT NULL,
  attempts     int  NOT NULL DEFAULT 0,
  max_attempts int  NOT NULL DEFAULT 10 CHECK (max_attempts >= 1),
  unique_key   text,
  every_ms     bigint, -- set for periodic jobs (jobs.Every)
  last_error   text,
  locked_by    text,
  locked_at    timestamptz,
  created_at   timestamptz NOT NULL,
  updated_at   timestamptz NOT NULL,
  finished_at  timestamptz
);
-- UniqueKey dedupes only while a job is active (pending/running/failed-awaiting-retry).
CREATE UNIQUE INDEX jobs_unique_active_idx ON platform.jobs (unique_key)
  WHERE unique_key IS NOT NULL AND status IN ('pending', 'running', 'failed');
CREATE INDEX jobs_due_idx    ON platform.jobs (run_at) WHERE status IN ('pending', 'failed');
CREATE INDEX jobs_status_idx ON platform.jobs (status, kind);
CREATE INDEX jobs_tenant_idx ON platform.jobs (tenant_id, created_at DESC) WHERE tenant_id IS NOT NULL;
CREATE INDEX jobs_finished_idx ON platform.jobs (finished_at) WHERE status IN ('done', 'dead');

-- ---------------------------------------------------------------------------
-- Audit log: append-only (owletly_app gets INSERT/SELECT only; triggers block
-- UPDATE/DELETE/TRUNCATE for everyone).
-- ---------------------------------------------------------------------------
CREATE TABLE platform.audit_log (
  id          uuid PRIMARY KEY,
  tenant_id   uuid,
  actor_type  text NOT NULL CHECK (actor_type IN ('user', 'api_key', 'system', 'platform_admin')),
  actor_id    text NOT NULL DEFAULT '',
  actor_name  text NOT NULL DEFAULT '',
  action      text NOT NULL,
  resource    text NOT NULL DEFAULT '',
  resource_id text NOT NULL DEFAULT '',
  before      jsonb,
  after       jsonb,
  ip          text NOT NULL DEFAULT '',
  request_id  text NOT NULL DEFAULT '',
  at          timestamptz NOT NULL
);
CREATE INDEX audit_tenant_at_idx ON platform.audit_log (tenant_id, at DESC, id DESC);
CREATE INDEX audit_at_idx        ON platform.audit_log (at DESC, id DESC);
CREATE INDEX audit_resource_idx  ON platform.audit_log (resource, resource_id);
CREATE INDEX audit_action_idx    ON platform.audit_log (action text_pattern_ops);

CREATE OR REPLACE FUNCTION platform.audit_log_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'platform.audit_log is append-only';
END
$$;
CREATE TRIGGER audit_log_no_update BEFORE UPDATE OR DELETE ON platform.audit_log
  FOR EACH ROW EXECUTE FUNCTION platform.audit_log_immutable();
CREATE TRIGGER audit_log_no_truncate BEFORE TRUNCATE ON platform.audit_log
  FOR EACH STATEMENT EXECUTE FUNCTION platform.audit_log_immutable();

-- ---------------------------------------------------------------------------
-- Incidents (ops control plane; mirrors kb/logbook/incidents)
-- ---------------------------------------------------------------------------
CREATE SEQUENCE platform.incident_code_seq;
CREATE TABLE platform.incidents (
  id          uuid PRIMARY KEY,
  tenant_id   uuid, -- NULL = platform-wide
  code        text NOT NULL UNIQUE
              DEFAULT ('INC-' || lpad(nextval('platform.incident_code_seq')::text, 4, '0')),
  title       text NOT NULL,
  severity    text NOT NULL CHECK (severity IN ('sev1', 'sev2', 'sev3', 'sev4')),
  status      text NOT NULL DEFAULT 'investigating'
              CHECK (status IN ('investigating', 'identified', 'monitoring', 'resolved')),
  module_id   text NOT NULL DEFAULT '',
  summary     text NOT NULL DEFAULT '',
  timeline    jsonb NOT NULL DEFAULT '[]'::jsonb,
  root_cause  text NOT NULL DEFAULT '',
  opened_by   text NOT NULL DEFAULT '',
  opened_at   timestamptz NOT NULL,
  resolved_at timestamptz,
  updated_at  timestamptz NOT NULL
);
CREATE INDEX incidents_status_idx ON platform.incidents (status, opened_at DESC);

-- ---------------------------------------------------------------------------
-- Idempotency keys for POST requests (24h)
-- ---------------------------------------------------------------------------
CREATE TABLE platform.idempotency_keys (
  scope            text NOT NULL, -- "<tenant>:<principal>" or "public:<ip>"
  key              text NOT NULL,
  method           text NOT NULL,
  path             text NOT NULL,
  request_hash     text NOT NULL,
  status_code      int  NOT NULL DEFAULT 0, -- 0 = in progress
  response_body    bytea,
  response_headers jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_at       timestamptz NOT NULL,
  expires_at       timestamptz NOT NULL,
  PRIMARY KEY (scope, key)
);
CREATE INDEX idempotency_expires_idx ON platform.idempotency_keys (expires_at);
