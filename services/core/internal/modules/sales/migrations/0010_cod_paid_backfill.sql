-- owletly sales 0010 (2026-12-22, BUG-1084 review): cod_paid_minor of the orders books echoed before 0009. Forward-only.
--
-- 0009 added cod_paid_minor (the part of the courier's COD collection already recorded as a payment of the order, books'
-- echo with method cod_courier, net of its refunds) with 0 for every existing row and left it to the order's next
-- payment row to derive it. A delivered order whose collection books had already echoed therefore kept the double
-- count (total − paid − cod_collected, 0 where the rest was owed) until money moved on it again — on the alpha's
-- production data, the very symptom of the bug. This derives it once for every order with a cod_courier row, exactly
-- as store.paymentTotals does: Σ received − Σ refunded of the rows with that method, never below 0, capped at
-- paid_minor. COD rows are never shield's held advance money (hold_ref ''), so no hold is left out. Orders without
-- such a row keep 0 (right: nothing of their collection is in paid_minor).

SET LOCAL app.bypass_rls = 'on'; -- the backfill touches every tenant (RLS is forced, also for the table owner)
UPDATE sales.orders o
   SET cod_paid_minor = LEAST(o.paid_minor, GREATEST(0, (
         SELECT coalesce(sum(CASE WHEN p.kind = 'refund' THEN -p.amount_minor ELSE p.amount_minor END), 0)
           FROM sales.order_payments p
          WHERE p.order_id = o.id AND p.method = 'cod_courier')))
 WHERE EXISTS (SELECT 1 FROM sales.order_payments p WHERE p.order_id = o.id AND p.method = 'cod_courier');
