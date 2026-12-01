-- identity: users, memberships, companies, API keys. Owned by Platform.
-- Forward-only: add 0002_*.sql for changes.

CREATE SCHEMA IF NOT EXISTS identity;

-- Users are GLOBAL (a person may belong to several workspaces), so this table
-- has no tenant_id and no RLS. Only the identity module reads it.
CREATE TABLE identity.users (
  id                uuid PRIMARY KEY,
  email             citext NOT NULL UNIQUE CHECK (length(email) BETWEEN 3 AND 254),
  name              text   NOT NULL DEFAULT '' CHECK (length(name) <= 200),
  password_hash     text   NOT NULL DEFAULT '',
  is_platform_admin boolean NOT NULL DEFAULT false,
  created_at        timestamptz NOT NULL,
  updated_at        timestamptz NOT NULL,
  last_login_at     timestamptz,
  disabled_at       timestamptz -- set by platform ops (identity.disable_user); blocks every login
);

-- Membership of a user in a tenant (workspace) with roles. Tenant-scoped.
CREATE TABLE identity.memberships (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  user_id     uuid NOT NULL REFERENCES identity.users(id) ON DELETE CASCADE,
  roles       text[] NOT NULL DEFAULT '{}',
  created_at  timestamptz NOT NULL,
  updated_at  timestamptz NOT NULL,
  disabled_at timestamptz, -- set by a workspace admin; blocks this workspace only
  CONSTRAINT memberships_tenant_user_uq UNIQUE (tenant_id, user_id)
);
CREATE INDEX memberships_user_idx ON identity.memberships (user_id);
CREATE INDEX memberships_tenant_created_idx ON identity.memberships (tenant_id, created_at, user_id);
SELECT platform.enable_tenant_rls('identity.memberships');

-- The legal entity behind a workspace (one per tenant for now).
CREATE TABLE identity.companies (
  id                      uuid PRIMARY KEY,
  tenant_id               uuid NOT NULL UNIQUE REFERENCES platform.tenants(id) ON DELETE CASCADE,
  name                    text NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
  legal_name              text NOT NULL DEFAULT '',
  country                 char(2) NOT NULL DEFAULT 'BD',
  currency                char(3) NOT NULL DEFAULT 'BDT',
  bin_vat_reg_no          text NOT NULL DEFAULT '', -- Bangladesh BIN / VAT registration number
  address                 jsonb NOT NULL DEFAULT '{}'::jsonb, -- contracts.Address
  fiscal_year_start_month int  NOT NULL DEFAULT 7 CHECK (fiscal_year_start_month BETWEEN 1 AND 12), -- BD: July
  timezone                text NOT NULL DEFAULT 'Asia/Dhaka',
  created_at              timestamptz NOT NULL,
  updated_at              timestamptz NOT NULL
);
SELECT platform.enable_tenant_rls('identity.companies');

-- API keys: only sha256(secret) is stored; prefix is for display.
CREATE TABLE identity.api_keys (
  id           uuid PRIMARY KEY,
  tenant_id    uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
  prefix       text NOT NULL,
  key_hash     text NOT NULL UNIQUE,
  roles        text[] NOT NULL DEFAULT '{}',
  created_by   uuid,
  created_at   timestamptz NOT NULL,
  last_used_at timestamptz,
  revoked_at   timestamptz
);
CREATE INDEX api_keys_tenant_idx ON identity.api_keys (tenant_id, created_at DESC);
SELECT platform.enable_tenant_rls('identity.api_keys');
