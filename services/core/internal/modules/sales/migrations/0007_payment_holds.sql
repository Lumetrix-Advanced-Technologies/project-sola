-- owletly sales 0007 (2026-12-18, BUG-1009): advance money shield holds to refund. Forward-only.
--
-- A late, duplicate or mismatching advance payment (shield.advance_fee.paid with unallocated = true) is owed back to
-- the shopper: its rows are recorded like any payment but count in neither paid_minor nor due_minor until shield
-- reinstates it (shield.advance_fee.allocated); orders.held_minor shows it. A hold is keyed by what links a payment row
-- to its advance, whichever of the hold and the money arrives first:
--   'attempt:<payments attempt id>'  online payments: the capture, its refunds and a lost chargeback carry the attempt
--   'advance:<advance fee id>'       the deprecated wallet rail: shield's row, books' echo of it and of its refunds
-- A released hold is never held again (a reinstated advance stays applied).

ALTER TABLE sales.order_payments ADD COLUMN hold_ref text NOT NULL DEFAULT '';
COMMENT ON COLUMN sales.order_payments.hold_ref IS 'The hold this money belongs to (sales.payment_holds.ref): attempt:<id> for online payments, advance:<id> for wallet advances, empty for other money';
-- rows recorded before: online payments carry their attempt in reference; a wallet advance without a trx id is keyed
-- by its advance
UPDATE sales.order_payments SET hold_ref = 'attempt:' || reference WHERE dedupe_key LIKE 'payments:%' AND reference <> '';
UPDATE sales.order_payments SET hold_ref = dedupe_key WHERE dedupe_key LIKE 'advance:%';

ALTER TABLE sales.orders ADD COLUMN held_minor bigint NOT NULL DEFAULT 0 CHECK (held_minor >= 0);
COMMENT ON COLUMN sales.orders.held_minor IS 'Advance money shield holds to refund (net of its refunds), left out of paid_minor (BUG-1009)';

CREATE TABLE sales.payment_holds (
  tenant_id  uuid NOT NULL REFERENCES platform.tenants(id),
  ref        text NOT NULL,
  order_id   uuid NOT NULL REFERENCES sales.orders(id),
  held       boolean NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, ref)
);
CREATE INDEX payment_holds_tenant_order_idx ON sales.payment_holds (tenant_id, order_id);
SELECT platform.enable_tenant_rls('sales.payment_holds');
COMMENT ON TABLE sales.payment_holds IS 'Advance payments shield holds to refund (held) or reinstated (released, final); rows of order_payments with this hold_ref do not count while held';
