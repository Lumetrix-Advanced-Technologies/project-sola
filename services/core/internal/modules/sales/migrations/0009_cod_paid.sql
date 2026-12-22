-- owletly sales 0009 (2026-12-22, BUG-1084): the courier's COD collection counted once. Forward-only.
--
-- Once books posts the courier's COD collection it publishes books.payment.recorded (method cod_courier, source_ref
-- order:<id>:cod), which sales records as a payment of the order: paid_minor then holds the collection, and so does
-- cod_collected_minor (the parcel's amount, BUG-1010). The due of a delivered order subtracted both, so a partial
-- collection (total 2,570, advance 120, collected 2,000) showed nothing due once books had echoed it, while the
-- invoice still showed 450. cod_paid_minor is the part of the collection already in paid_minor (derived from the
-- payment rows, like paid_minor): the due subtracts only the rest of cod_collected_minor. Existing rows: 0 here;
-- 0010_cod_paid_backfill.sql derives it once for the orders whose collection books had already echoed, and every
-- later payment row of an order re-derives it.

ALTER TABLE sales.orders ADD COLUMN cod_paid_minor bigint NOT NULL DEFAULT 0 CHECK (cod_paid_minor >= 0);
COMMENT ON COLUMN sales.orders.cod_paid_minor IS 'The part of cod_collected_minor already recorded as a payment of the order (books'' echo of the COD collection, method cod_courier), net of its refunds (BUG-1084)';
