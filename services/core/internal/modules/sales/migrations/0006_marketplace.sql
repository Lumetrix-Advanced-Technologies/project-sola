-- owletly sales: marketplace orders imported by owletly connect (ADR-0025 §2, D-741). Forward-only.
--
-- 1. Channel 'marketplace': an order placed on a connected store or marketplace (Shopify, Daraz, Amazon, ...).
-- 2. source.marketplace = {connection_id, platform, external_order_id, external_number, platform_collected,
--    fulfilled_by_channel} (contracts.MarketplaceRef). Two generated columns expose the identifiers and a unique index
--    makes the import idempotent per (tenant, connection, external order id): a channel order can never become two
--    owletly orders, whatever retries or concurrent webhooks do (Orders.ImportOrder also uses the idempotency key
--    "marketplace:<connection>:<external order id>").
ALTER TABLE sales.orders DROP CONSTRAINT IF EXISTS orders_channel_check;
ALTER TABLE sales.orders ADD CONSTRAINT orders_channel_check
  CHECK (channel IN ('messenger','instagram','whatsapp','live_stream','web','pos','manual','marketplace'));

ALTER TABLE sales.orders
  ADD COLUMN marketplace_connection_id uuid GENERATED ALWAYS AS ((source #>> '{marketplace,connection_id}')::uuid) STORED,
  ADD COLUMN marketplace_order_id text GENERATED ALWAYS AS (source #>> '{marketplace,external_order_id}') STORED;
CREATE UNIQUE INDEX orders_marketplace_uidx ON sales.orders (tenant_id, marketplace_connection_id, marketplace_order_id)
  WHERE marketplace_order_id IS NOT NULL;
COMMENT ON COLUMN sales.orders.marketplace_order_id IS 'The channel''s order id of a marketplace order (from source.marketplace; unique per connection)';
