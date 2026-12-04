-- owletly pulse: index for the daily KPI aggregation.
-- computeKPI filters order_economics with
--   placed_on = d OR delivered_on = d OR failed_on = d OR cancelled_on = d OR dispatched_on = d
-- Postgres can only answer an OR through a bitmap scan when every arm has an index; cancelled_on was the one
-- without (0002 is already applied in shared environments and is forward-only, hence this file).
CREATE INDEX IF NOT EXISTS order_econ_cancelled_idx ON pulse.order_economics (tenant_id, cancelled_on);
