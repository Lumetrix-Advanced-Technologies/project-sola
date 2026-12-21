-- owletly sales 0003 (review fixes, 2026-11-21). Forward-only; 0002 is applied in shared environments.
--
-- 1. Refunds: books publishes books.payment.recorded for outbound payments too (refunds of an
--    order's advance / COD money). They were counted as money received; they are now stored as
--    kind 'refund' and subtracted from paid_minor (BUG: refunds increased paid_minor).
ALTER TABLE sales.order_payments DROP CONSTRAINT order_payments_kind_check;
ALTER TABLE sales.order_payments ADD CONSTRAINT order_payments_kind_check
  CHECK (kind IN ('prepaid','advance','payment','refund'));

-- 2. Data-subject erasure (security.md §6.5): crm.contact.archived with reason 'erasure' anonymises
--    the customer snapshot on the contact's orders. Orders still in flight (confirmed, not yet
--    delivered/refused/returned/cancelled) keep what the courier needs and are anonymised when they
--    reach a terminal status.
ALTER TABLE sales.orders ADD COLUMN pii_erasure_requested_at timestamptz;
ALTER TABLE sales.orders ADD COLUMN pii_erased_at timestamptz;
COMMENT ON COLUMN sales.orders.pii_erasure_requested_at IS 'crm erasure received while the order was in flight; PII is erased on its terminal transition';
COMMENT ON COLUMN sales.orders.pii_erased_at IS 'customer name/phone/email/street and notes were erased (data-subject request)';
