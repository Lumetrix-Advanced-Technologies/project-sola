-- owletly sales 0011 (2026-12-23, public beta track B1): the branch an order belongs to. Forward-only.
--
-- Denormalised from stock's branch dimension (stock.branches, no FK across schemas, D-048) and filled by the
-- writing command: create resolves the explicit branch_id or the workspace's default branch through
-- contracts.Branches (contracts.DefaultBranchID when the port is absent). Every order that exists is backfilled to
-- its workspace's default branch: platform.default_branch_id(tenant_id) is the id stock's migration creates that
-- branch under (platform 0005), so no read of stock's schema is needed and the module order does not matter.
SET LOCAL app.bypass_rls = 'on'; -- the backfill touches every tenant (RLS is forced, also for the table owner)
ALTER TABLE sales.orders ADD COLUMN branch_id uuid;
UPDATE sales.orders SET branch_id = platform.default_branch_id(tenant_id) WHERE branch_id IS NULL;
ALTER TABLE sales.orders ALTER COLUMN branch_id SET NOT NULL;
CREATE INDEX orders_tenant_branch_idx ON sales.orders (tenant_id, branch_id, created_at DESC, id DESC);
COMMENT ON COLUMN sales.orders.branch_id IS 'The branch (stock.branches, no FK) the order was taken for; the default branch unless the creator named one';
