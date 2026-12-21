-- books 0043 (2026-12-18, BUG-1009): an advance shield holds to refund is the shopper's money, not a payment of the
-- order. A late, duplicate or mismatching advance (shield.advance_fee.paid with unallocated = true) stays a customer
-- advance (2310) owed back to the shopper: it never settles the order's invoice (at capture, at invoicing, after a
-- refund) and the advance policy never forfeits it, until shield reinstates it (shield.advance_fee.allocated). The
-- hold and the money arrive on different events in any order, so a hold is remembered by what links it to the
-- payment, before the payment is booked if need be:
--   'attempt:<payments attempt id>'  an advance collected through payments (source_ref attempt:<id>:captured[:advance])
--   'advance:<advance fee id>'       the deprecated wallet rail (source module shield, source_ref advance:<id>)
-- A released hold is final (a reinstated advance stays applied).

ALTER TABLE books.payments ADD COLUMN held_for_refund boolean NOT NULL DEFAULT false;
COMMENT ON COLUMN books.payments.held_for_refund IS 'An advance shield holds to refund (late, duplicate, mismatching): a customer advance never applied to the order nor forfeited while true (BUG-1009)';

CREATE TABLE books.payment_holds (
  tenant_id  uuid NOT NULL REFERENCES platform.tenants(id),
  ref        text NOT NULL,
  order_id   uuid,
  held       boolean NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, ref)
);
SELECT platform.enable_tenant_rls('books.payment_holds');
COMMENT ON TABLE books.payment_holds IS 'Advances shield holds to refund (held) or reinstated (released, final), keyed attempt:<id> or advance:<id>';
