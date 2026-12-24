-- owletly stock: branch prices and promotions (public beta, track B7; flag stock.branch_pricing).
--
-- stock.branch_prices overrides a product's list price at one branch (QuotePrice with that branch: the branch price
-- is the regular price there; season, off-season and events apply on top of it as they do on the list price). A
-- removed branch price is archived, not deleted, so the till's catalogue feed sees that prices moved.
CREATE TABLE stock.branch_prices (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  branch_id   uuid NOT NULL,
  product_id  uuid NOT NULL,
  price_minor bigint NOT NULL CHECK (price_minor >= 0),
  currency    char(3) NOT NULL, -- the product's (checked by the writing command)
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL,
  updated_at  timestamptz NOT NULL,
  archived_at timestamptz,
  CONSTRAINT branch_prices_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT branch_prices_branch_product_uq UNIQUE (tenant_id, branch_id, product_id),
  CONSTRAINT branch_prices_branch_fk FOREIGN KEY (tenant_id, branch_id) REFERENCES stock.branches (tenant_id, id),
  CONSTRAINT branch_prices_product_fk FOREIGN KEY (tenant_id, product_id) REFERENCES stock.products (tenant_id, id)
);
CREATE INDEX branch_prices_tenant_product_idx ON stock.branch_prices (tenant_id, product_id) WHERE archived_at IS NULL;
CREATE INDEX branch_prices_tenant_updated_idx ON stock.branch_prices (tenant_id, branch_id, updated_at);
SELECT platform.enable_tenant_rls('stock.branch_prices');
COMMENT ON TABLE stock.branch_prices IS 'A product''s regular price at one branch, overriding its list price there (B7)';

-- Promotions limited to branches: an event with branch_ids applies only when the quote is for one of them (sales and
-- the POS pass the order's branch; online channels pass none, so they never see a branch promotion). '{}' = every
-- branch and every channel, as before. Element FKs are not possible on an array: the writing command checks each id.
ALTER TABLE stock.price_events ADD COLUMN branch_ids uuid[] NOT NULL DEFAULT '{}';
COMMENT ON COLUMN stock.price_events.branch_ids IS 'branches the event is limited to; empty = every branch and channel (B7)';

-- The overlap guard keeps its meaning for workspace-wide events. A branch event at the same scope and priority as a
-- workspace-wide one is not ambiguous (it is the more specific at its branches, pricing.go), and two branch events
-- conflict only when their branch sets meet, which a gist EXCLUDE cannot express on uuid[]: the writing command checks
-- that under a per-tenant advisory lock.
ALTER TABLE stock.price_events DROP CONSTRAINT price_events_no_overlap;
ALTER TABLE stock.price_events ADD CONSTRAINT price_events_no_overlap EXCLUDE USING gist (
  tenant_id WITH =, scope WITH =, scope_key WITH =, priority WITH =, period WITH &&)
  WHERE (archived_at IS NULL AND cardinality(branch_ids) = 0);
