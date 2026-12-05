-- owletly connect 0005 — money a channel paid back to the buyer before paying it out (an order cancelled or refunded
-- on the channel) is refunded out of the connection's clearing account and the order leaves the clearing view with
-- settlement 'refunded' (found by the E2E scenario TestConnect, 2026-12-04). Data only gains a value; nothing moves.
ALTER TABLE connect.order_links DROP CONSTRAINT IF EXISTS order_links_settlement_check;
ALTER TABLE connect.order_links ADD CONSTRAINT order_links_settlement_check
  CHECK (settlement IN ('', 'payout', 'manual', 'refunded'));
