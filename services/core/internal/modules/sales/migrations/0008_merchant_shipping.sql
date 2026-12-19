-- owletly sales 0008 (2026-12-18, BUG-0490): international delivery. Forward-only.
--
-- A workspace outside Bangladesh charges its own shipping (countrypack.DeliveryMerchantShipping; founders' default of
-- 2026-12-18 under D-1097): its orders are priced in the zone 'shipping' (the merchant's flat rate per order, free over
-- its threshold) or 'pickup' (the customer collects the order: no charge, no shipping address). Bangladeshi orders keep
-- 'inside_dhaka' / 'outside_dhaka'. Existing rows are unchanged.

ALTER TABLE sales.orders DROP CONSTRAINT IF EXISTS orders_delivery_zone_check;
ALTER TABLE sales.orders ADD CONSTRAINT orders_delivery_zone_check
  CHECK (delivery_zone IN ('inside_dhaka', 'outside_dhaka', 'shipping', 'pickup'));
COMMENT ON COLUMN sales.orders.delivery_zone IS
  'How delivery was priced: inside_dhaka | outside_dhaka (Bangladesh courier zones), shipping | pickup (merchant shipping outside Bangladesh, BUG-0490)';
