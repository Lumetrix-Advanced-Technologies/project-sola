-- testmod: reference module used by platform integration tests.
CREATE SCHEMA IF NOT EXISTS testmod;

CREATE TABLE testmod.items (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL,
  name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
  price_minor bigint NOT NULL DEFAULT 0,
  currency    char(3) NOT NULL DEFAULT 'BDT',
  created_at  timestamptz NOT NULL
);
CREATE INDEX items_tenant_created_idx ON testmod.items (tenant_id, created_at, id);
SELECT platform.enable_tenant_rls('testmod.items');
