-- owletly pulse 0007 (2026-12-23, public beta track B1): the branch an order's economics belong to. Forward-only.
--
-- Denormalised from the order's branch (sales.orders.branch_id, which sales stamps on every sales.order.* event; no
-- FK across schemas, D-048) and filled by the projection: a fact that names a branch sets it, a row created from an
-- event older than branches (or a seeded snapshot without one) takes the workspace's default branch. Every row that
-- exists is backfilled to its workspace's default branch: platform.default_branch_id(tenant_id) is the id stock's
-- migration creates that branch under (platform 0005), so pulse reads no other module's schema. The daily KPI cache
-- (pulse.daily_kpis) keeps no branch dimension: a branch's overview is aggregated from order_economics on read.
SET LOCAL app.bypass_rls = 'on'; -- the backfill touches every tenant (RLS is forced, also for the table owner)
ALTER TABLE pulse.order_economics ADD COLUMN branch_id uuid;
UPDATE pulse.order_economics SET branch_id = platform.default_branch_id(tenant_id) WHERE branch_id IS NULL;
ALTER TABLE pulse.order_economics ALTER COLUMN branch_id SET NOT NULL;
CREATE INDEX order_econ_branch_idx ON pulse.order_economics (tenant_id, branch_id, created_on);
COMMENT ON COLUMN pulse.order_economics.branch_id IS 'The order''s branch (sales.orders.branch_id, no FK): the default branch unless the order event named one';
