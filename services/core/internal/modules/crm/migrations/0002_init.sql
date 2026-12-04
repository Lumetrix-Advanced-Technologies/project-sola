-- owletly crm: contacts, channel identities, pipeline, activities, timeline,
-- order-fact projection (stats) and segments.
-- Conventions: kb/architecture/data-model.md §3. Every table is a tenant
-- table (tenant_id first after id, forced RLS). Ids are generated in Go.

-- ---------------------------------------------------------------------------
-- contacts
-- ---------------------------------------------------------------------------
CREATE TABLE crm.contacts (
  id               uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  kind             text NOT NULL DEFAULT 'person' CHECK (kind IN ('person', 'company')),
  name             text NOT NULL DEFAULT '' CHECK (length(name) <= 200),
  phone_e164       text CHECK (phone_e164 ~ '^\+[1-9][0-9]{6,14}$'),
  phone_hmac       text CHECK (phone_hmac ~ '^[0-9a-f]{64}$'),
  pepper_version   int,
  email            citext CHECK (email IS NULL OR length(email) BETWEEN 3 AND 254),
  addresses        jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(addresses) = 'array'),
  district         text, -- denormalised from the default address (segment filter)
  tags             text[] NOT NULL DEFAULT '{}',
  lifecycle        text NOT NULL DEFAULT 'lead' CHECK (lifecycle IN ('lead', 'customer', 'vendor', 'blocked')),
  source_channel   text,
  locale           text CHECK (locale IN ('bn', 'en', 'banglish')),
  marketing_opt_in boolean NOT NULL DEFAULT false,
  opted_in_at      timestamptz,
  owner_user_id    uuid, -- identity user (no FK across schemas, D-048)
  notes            text NOT NULL DEFAULT '' CHECK (length(notes) <= 10000),
  avatar_url       text,
  -- stats: projection of crm.order_facts (recomputed, never incremented blindly)
  orders_count     int NOT NULL DEFAULT 0 CHECK (orders_count >= 0),
  delivered_count  int NOT NULL DEFAULT 0 CHECK (delivered_count >= 0),
  refused_count    int NOT NULL DEFAULT 0 CHECK (refused_count >= 0),
  returned_count   int NOT NULL DEFAULT 0 CHECK (returned_count >= 0),
  cancelled_count  int NOT NULL DEFAULT 0 CHECK (cancelled_count >= 0),
  ltv_minor        bigint NOT NULL DEFAULT 0,
  currency         char(3) NOT NULL DEFAULT 'BDT',
  last_order_at    timestamptz,
  first_seen_at    timestamptz NOT NULL,
  -- latest shield assessment seen for this contact (shield.assessment.completed)
  risk_score       int CHECK (risk_score BETWEEN 0 AND 100),
  risk_decision    text,
  risk_assessed_at timestamptz,
  merged_into_id   uuid REFERENCES crm.contacts(id),
  archived_at      timestamptz,
  anonymized_at    timestamptz,
  version          int NOT NULL DEFAULT 1,
  created_at       timestamptz NOT NULL,
  updated_at       timestamptz NOT NULL,
  CONSTRAINT contacts_not_self_merged CHECK (merged_into_id IS NULL OR merged_into_id <> id),
  CONSTRAINT contacts_opt_in_time CHECK (NOT marketing_opt_in OR opted_in_at IS NOT NULL)
);
COMMENT ON TABLE crm.contacts IS 'CRM contacts (people and companies). Merged duplicates stay as tombstones (merged_into_id, archived_at, no phone).';
COMMENT ON COLUMN crm.contacts.phone_hmac IS 'HMAC-SHA256(OWLETLY_PII_PEPPER, phone_e164) — kept after erasure (ADR-0010)';
COMMENT ON COLUMN crm.contacts.ltv_minor IS 'Σ total_minor of delivered orders in currency (minor units)';
CREATE UNIQUE INDEX contacts_tenant_phone_uq ON crm.contacts (tenant_id, phone_e164) WHERE phone_e164 IS NOT NULL;
CREATE INDEX contacts_tenant_created_idx ON crm.contacts (tenant_id, created_at DESC, id DESC);
CREATE INDEX contacts_tenant_hmac_idx ON crm.contacts (tenant_id, phone_hmac) WHERE phone_hmac IS NOT NULL;
CREATE INDEX contacts_tenant_email_idx ON crm.contacts (tenant_id, email) WHERE email IS NOT NULL;
CREATE INDEX contacts_tenant_merged_idx ON crm.contacts (tenant_id, merged_into_id) WHERE merged_into_id IS NOT NULL;
CREATE INDEX contacts_tenant_last_order_idx ON crm.contacts (tenant_id, last_order_at);
-- GIN indexes cannot lead with tenant_id without btree_gin (data-model C4 deviation, documented in modules/crm.md).
CREATE INDEX contacts_tags_gin ON crm.contacts USING gin (tags);
CREATE INDEX contacts_name_trgm ON crm.contacts USING gin (name gin_trgm_ops);
SELECT platform.enable_tenant_rls('crm.contacts');

-- ---------------------------------------------------------------------------
-- channel identities (PSID, IGSID, wa_id ...)
-- ---------------------------------------------------------------------------
CREATE TABLE crm.channel_identities (
  id           uuid PRIMARY KEY,
  tenant_id    uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  contact_id   uuid NOT NULL REFERENCES crm.contacts(id),
  channel      text NOT NULL CHECK (channel IN ('messenger', 'instagram', 'whatsapp', 'live_stream', 'web', 'pos', 'manual')),
  external_id  text NOT NULL CHECK (length(external_id) BETWEEN 1 AND 200),
  account_id   text NOT NULL DEFAULT '',
  profile      jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(profile) = 'object'),
  last_seen_at timestamptz,
  created_at   timestamptz NOT NULL,
  updated_at   timestamptz NOT NULL,
  CONSTRAINT channel_identities_uq UNIQUE (tenant_id, channel, external_id)
);
CREATE INDEX channel_identities_contact_idx ON crm.channel_identities (tenant_id, contact_id);
SELECT platform.enable_tenant_rls('crm.channel_identities');

-- ---------------------------------------------------------------------------
-- pipelines, stages, deals
-- ---------------------------------------------------------------------------
CREATE TABLE crm.pipelines (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
  position    int NOT NULL DEFAULT 0,
  archived_at timestamptz,
  created_at  timestamptz NOT NULL,
  updated_at  timestamptz NOT NULL
);
CREATE UNIQUE INDEX pipelines_tenant_name_uq ON crm.pipelines (tenant_id, lower(name)) WHERE archived_at IS NULL;
SELECT platform.enable_tenant_rls('crm.pipelines');

CREATE TABLE crm.stages (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  pipeline_id uuid NOT NULL REFERENCES crm.pipelines(id),
  name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
  probability int NOT NULL DEFAULT 0 CHECK (probability BETWEEN 0 AND 100),
  position    int NOT NULL DEFAULT 0,
  is_won      boolean NOT NULL DEFAULT false,
  is_lost     boolean NOT NULL DEFAULT false,
  archived_at timestamptz,
  created_at  timestamptz NOT NULL,
  updated_at  timestamptz NOT NULL,
  CONSTRAINT stages_won_xor_lost CHECK (NOT (is_won AND is_lost))
);
CREATE UNIQUE INDEX stages_pipeline_name_uq ON crm.stages (tenant_id, pipeline_id, lower(name)) WHERE archived_at IS NULL;
CREATE INDEX stages_pipeline_pos_idx ON crm.stages (tenant_id, pipeline_id, position);
SELECT platform.enable_tenant_rls('crm.stages');

CREATE TABLE crm.deals (
  id               uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  contact_id       uuid NOT NULL REFERENCES crm.contacts(id),
  pipeline_id      uuid NOT NULL REFERENCES crm.pipelines(id),
  stage_id         uuid NOT NULL REFERENCES crm.stages(id),
  title            text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
  value_minor      bigint NOT NULL DEFAULT 0 CHECK (value_minor >= 0),
  currency         char(3) NOT NULL DEFAULT 'BDT',
  expected_close   date,
  owner_user_id    uuid,
  source           jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(source) = 'object'), -- {kind, ad_id, campaign_id, conversation_id, channel}
  source_ref       text, -- idempotency key for automated deals, e.g. "conversation:<id>"
  status           text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'won', 'lost')),
  lost_reason      text CHECK (lost_reason IS NULL OR length(lost_reason) <= 500),
  notes            text NOT NULL DEFAULT '' CHECK (length(notes) <= 10000),
  stage_entered_at timestamptz NOT NULL,
  last_activity_at timestamptz,
  closed_at        timestamptz,
  archived_at      timestamptz,
  version          int NOT NULL DEFAULT 1,
  created_at       timestamptz NOT NULL,
  updated_at       timestamptz NOT NULL,
  CONSTRAINT deals_lost_reason_only_when_lost CHECK (status = 'lost' OR lost_reason IS NULL),
  CONSTRAINT deals_closed_at CHECK ((status = 'open') = (closed_at IS NULL))
);
CREATE INDEX deals_board_idx ON crm.deals (tenant_id, pipeline_id, stage_id, status);
CREATE INDEX deals_contact_idx ON crm.deals (tenant_id, contact_id);
CREATE INDEX deals_owner_idx ON crm.deals (tenant_id, owner_user_id, status);
CREATE INDEX deals_created_idx ON crm.deals (tenant_id, created_at DESC, id DESC);
CREATE UNIQUE INDEX deals_source_ref_uq ON crm.deals (tenant_id, source_ref) WHERE source_ref IS NOT NULL;
SELECT platform.enable_tenant_rls('crm.deals');

CREATE TABLE crm.deal_stage_history (
  id            uuid PRIMARY KEY,
  tenant_id     uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  deal_id       uuid NOT NULL REFERENCES crm.deals(id),
  from_stage_id uuid REFERENCES crm.stages(id),
  to_stage_id   uuid NOT NULL REFERENCES crm.stages(id),
  actor         text NOT NULL DEFAULT '',
  at            timestamptz NOT NULL
);
CREATE INDEX deal_stage_history_deal_idx ON crm.deal_stage_history (tenant_id, deal_id, at);
SELECT platform.enable_tenant_rls('crm.deal_stage_history');

-- ---------------------------------------------------------------------------
-- activities (calls, notes, tasks, meetings, messages)
-- ---------------------------------------------------------------------------
CREATE TABLE crm.activities (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  type        text NOT NULL CHECK (type IN ('call', 'note', 'task', 'meeting', 'message')),
  subject     text NOT NULL CHECK (length(subject) BETWEEN 1 AND 200),
  body        text NOT NULL DEFAULT '' CHECK (length(body) <= 10000),
  due_at      timestamptz,
  done_at     timestamptz,
  contact_id  uuid REFERENCES crm.contacts(id),
  deal_id     uuid REFERENCES crm.deals(id),
  user_id     uuid, -- assignee (tasks) / author (others); identity user, no FK
  created_by  uuid,
  source_ref  text, -- idempotency key for automated activities
  created_at  timestamptz NOT NULL,
  updated_at  timestamptz NOT NULL,
  CONSTRAINT activities_target CHECK (contact_id IS NOT NULL OR deal_id IS NOT NULL)
);
CREATE INDEX activities_contact_idx ON crm.activities (tenant_id, contact_id, created_at DESC);
CREATE INDEX activities_deal_idx ON crm.activities (tenant_id, deal_id, created_at DESC);
CREATE INDEX activities_open_tasks_idx ON crm.activities (tenant_id, user_id, due_at) WHERE type = 'task' AND done_at IS NULL;
CREATE INDEX activities_created_idx ON crm.activities (tenant_id, created_at DESC, id DESC);
CREATE UNIQUE INDEX activities_source_ref_uq ON crm.activities (tenant_id, source_ref) WHERE source_ref IS NOT NULL;
SELECT platform.enable_tenant_rls('crm.activities');

-- ---------------------------------------------------------------------------
-- timeline: system facts about a contact (orders, risk, merges, conversations)
-- ---------------------------------------------------------------------------
CREATE TABLE crm.timeline_events (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  contact_id  uuid NOT NULL REFERENCES crm.contacts(id),
  kind        text NOT NULL CHECK (length(kind) BETWEEN 1 AND 100),
  summary     text NOT NULL DEFAULT '' CHECK (length(summary) <= 500),
  data        jsonb NOT NULL DEFAULT '{}'::jsonb,
  occurred_at timestamptz NOT NULL,
  dedupe_key  text, -- "<event id>:<kind>" for consumed events (idempotency)
  created_at  timestamptz NOT NULL
);
CREATE INDEX timeline_events_contact_idx ON crm.timeline_events (tenant_id, contact_id, occurred_at DESC, id DESC);
CREATE UNIQUE INDEX timeline_events_dedupe_uq ON crm.timeline_events (tenant_id, dedupe_key) WHERE dedupe_key IS NOT NULL;
SELECT platform.enable_tenant_rls('crm.timeline_events');

-- ---------------------------------------------------------------------------
-- order facts: crm's projection of sales orders (stats source of truth)
-- ---------------------------------------------------------------------------
CREATE TABLE crm.order_facts (
  id           uuid PRIMARY KEY, -- = sales order id (no FK across schemas, D-048)
  tenant_id    uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  contact_id   uuid NOT NULL REFERENCES crm.contacts(id),
  number       text NOT NULL DEFAULT '',
  status       text NOT NULL CHECK (status IN ('draft', 'pending_verification', 'voice_confirming', 'advance_required',
                 'ready_for_dispatch', 'dispatched', 'delivered', 'refused', 'returned', 'cancelled')),
  status_rank  int NOT NULL,
  status_at    timestamptz NOT NULL, -- occurred_at of the event that set status (out-of-order guard)
  total_minor  bigint NOT NULL DEFAULT 0,
  total_at     timestamptz NOT NULL, -- occurred_at of the event that set total_minor
  currency     char(3) NOT NULL DEFAULT 'BDT',
  channel      text,
  placed_at    timestamptz,
  delivered_at timestamptz,
  source       text NOT NULL DEFAULT 'sales' CHECK (source IN ('sales', 'import')),
  created_at   timestamptz NOT NULL,
  updated_at   timestamptz NOT NULL
);
COMMENT ON TABLE crm.order_facts IS 'Projection of sales.order.* events (source=sales) and imported history (source=import); contact stats are recomputed from it';
CREATE INDEX order_facts_contact_idx ON crm.order_facts (tenant_id, contact_id);
SELECT platform.enable_tenant_rls('crm.order_facts');

-- ---------------------------------------------------------------------------
-- segments
-- ---------------------------------------------------------------------------
CREATE TABLE crm.segments (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
  description text NOT NULL DEFAULT '' CHECK (length(description) <= 1000),
  rules       jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(rules) = 'object'),
  created_by  uuid,
  created_at  timestamptz NOT NULL,
  updated_at  timestamptz NOT NULL
);
CREATE UNIQUE INDEX segments_tenant_name_uq ON crm.segments (tenant_id, lower(name));
SELECT platform.enable_tenant_rls('crm.segments');
