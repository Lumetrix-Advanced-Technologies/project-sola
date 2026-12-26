-- owletly stock: branches (public beta, track B1). A branch is a shop, outlet or office: the dimension orders,
-- stock operations and journal lines are reported by. Every workspace has exactly one default branch (never
-- archived) and each branch one default warehouse; every warehouse belongs to a branch.
--
-- Backfill: every existing tenant gets its default branch under the DETERMINISTIC id
-- platform.default_branch_id(tenant_id) (platform 0005: books, sales and pulse backfill their rows to the same id
-- without reading this schema), named after the tenant's default warehouse when it has one ("Main branch"
-- otherwise); every existing warehouse joins it, and existing operations take their warehouse's branch (the
-- default branch when they name no warehouse). branch_id on operations is filled by the writing command
-- (recordOperation), not by a trigger: an operation's branch is decided when it is planned, from the explicit
-- branch_id of POST /moves or the warehouse of its moves.
CREATE TABLE stock.branches (
  id                   uuid PRIMARY KEY,
  tenant_id            uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  code                 text NOT NULL CHECK (code ~ '^[A-Z0-9][A-Z0-9_-]{0,31}$'),
  name                 text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  address              jsonb NOT NULL DEFAULT '{}'::jsonb, -- contracts.Address
  trade_licence        text NOT NULL DEFAULT '' CHECK (length(trade_licence) <= 64),
  bin                  text NOT NULL DEFAULT '' CHECK (length(bin) <= 32), -- VAT registration (BIN); '' = none
  phone                text NOT NULL DEFAULT '' CHECK (length(phone) <= 32),
  opening_hours        jsonb NOT NULL DEFAULT '{}'::jsonb, -- {"mon": "10:00-21:00", ..., "fri": "closed"}
  timezone             text NOT NULL DEFAULT 'Asia/Dhaka' CHECK (length(timezone) BETWEEN 1 AND 64),
  is_default           boolean NOT NULL DEFAULT false,
  default_warehouse_id uuid, -- the branch's own stock; FK added below (warehouses point back at branches)
  created_at           timestamptz NOT NULL,
  updated_at           timestamptz NOT NULL,
  archived_at          timestamptz,
  CONSTRAINT branches_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT branches_tenant_code_uq UNIQUE (tenant_id, code),
  CONSTRAINT branches_default_live_ck CHECK (NOT is_default OR archived_at IS NULL)
);
CREATE UNIQUE INDEX branches_one_default_uq ON stock.branches (tenant_id) WHERE is_default;
SELECT platform.enable_tenant_rls('stock.branches');
COMMENT ON TABLE stock.branches IS 'Shops, outlets and offices: the branch dimension (one default per tenant; each with a default warehouse)';

SET LOCAL app.bypass_rls = 'on'; -- the backfill touches every tenant (RLS is forced, also for the table owner)

-- Every tenant that exists gets its default branch (the implicit main branch), named after its default warehouse.
INSERT INTO stock.branches (id, tenant_id, code, name, address, is_default, created_at, updated_at)
SELECT platform.default_branch_id(t.id), t.id, 'MAIN',
       CASE WHEN w.name IS NULL OR w.name = 'Main warehouse' THEN 'Main branch' ELSE w.name END,
       coalesce(w.address, '{}'::jsonb), true, now(), now()
FROM platform.tenants t
LEFT JOIN stock.warehouses w ON w.tenant_id = t.id AND w.is_default AND w.archived_at IS NULL;

-- Warehouses belong to a branch; the default warehouse of the workspace becomes the default branch's.
ALTER TABLE stock.warehouses ADD COLUMN branch_id uuid;
UPDATE stock.warehouses w SET branch_id = b.id FROM stock.branches b WHERE b.tenant_id = w.tenant_id AND b.is_default;
ALTER TABLE stock.warehouses ALTER COLUMN branch_id SET NOT NULL,
  ADD CONSTRAINT warehouses_branch_fk FOREIGN KEY (tenant_id, branch_id) REFERENCES stock.branches (tenant_id, id);
CREATE INDEX warehouses_tenant_branch_idx ON stock.warehouses (tenant_id, branch_id);

ALTER TABLE stock.branches
  ADD CONSTRAINT branches_default_warehouse_fk FOREIGN KEY (tenant_id, default_warehouse_id) REFERENCES stock.warehouses (tenant_id, id);
UPDATE stock.branches b SET default_warehouse_id = w.id
FROM stock.warehouses w WHERE w.tenant_id = b.tenant_id AND w.branch_id = b.id AND w.is_default AND w.archived_at IS NULL;
-- a tenant whose default warehouse is archived (or none flagged): the first live warehouse of the branch
UPDATE stock.branches b SET default_warehouse_id = (
  SELECT w.id FROM stock.warehouses w WHERE w.tenant_id = b.tenant_id AND w.branch_id = b.id AND w.archived_at IS NULL
  ORDER BY w.code, w.id LIMIT 1)
WHERE b.default_warehouse_id IS NULL;

-- Operations: the branch they were done for (denormalised; filled by recordOperation).
ALTER TABLE stock.operations ADD COLUMN branch_id uuid;
UPDATE stock.operations o SET branch_id = w.branch_id FROM stock.warehouses w
  WHERE w.tenant_id = o.tenant_id AND w.id = o.warehouse_id;
UPDATE stock.operations SET branch_id = platform.default_branch_id(tenant_id) WHERE branch_id IS NULL;
ALTER TABLE stock.operations ALTER COLUMN branch_id SET NOT NULL,
  ADD CONSTRAINT operations_branch_fk FOREIGN KEY (tenant_id, branch_id) REFERENCES stock.branches (tenant_id, id);
CREATE INDEX operations_tenant_branch_idx ON stock.operations (tenant_id, branch_id, created_at DESC, id DESC);
