-- owletly connect, 2026-12-05 review (money lens): a channel that lowers an order after it was imported. Forward-only,
-- additive.
--
-- reduced_minor  what the channel took off the order after import (items it cancelled, partial refunds to the buyer)
--                that connect has applied: the sales order (before dispatch) or its invoice (a credit note) lowered,
--                and the recorded channel payment refunded by it out of the clearing account. The money the channel
--                still owes for the order is total_minor − fee_minor − reduced_minor.
ALTER TABLE connect.order_links
  ADD COLUMN reduced_minor bigint NOT NULL DEFAULT 0 CHECK (reduced_minor >= 0);
