-- owletly pos: what the POS app needs (public beta, track B4; kb/architecture/modules/pos.md §3, §12).
--
-- Registers: the merchant's own bKash merchant number and the payload of their own bKash QR, which the till shows the
-- customer (record-only: Owletly never initiates, holds or settles a counter payment, D-587 / D-1679), the receipt
-- paper width (58 or 80 mm, printed through the system print dialog, D-1680) and whether the receipt carries the
-- optional "Owletly" footer (off by default, D-1081).
--
-- Sales: an offline sale names the session it was rung up in. A sale replayed after its session was counted and
-- closed is recorded in that session as late, and the session's expected cash and variance are restated with a
-- correcting entry (late_entry_id; pos.md §3). Existing rows are on time.
ALTER TABLE pos.registers
  ADD COLUMN bkash_merchant_number text NOT NULL DEFAULT ''
    CONSTRAINT registers_bkash_number_ck CHECK (bkash_merchant_number = '' OR bkash_merchant_number ~ '^01[3-9][0-9]{8}$'),
  ADD COLUMN bkash_qr_payload text NOT NULL DEFAULT ''
    CONSTRAINT registers_bkash_qr_ck CHECK (length(bkash_qr_payload) <= 1000),
  ADD COLUMN receipt_width_mm smallint NOT NULL DEFAULT 80
    CONSTRAINT registers_receipt_width_ck CHECK (receipt_width_mm IN (58, 80)),
  ADD COLUMN receipt_owletly_footer boolean NOT NULL DEFAULT false;
COMMENT ON COLUMN pos.registers.bkash_qr_payload IS 'The text of the merchant''s own bKash QR (the app draws it); never a payment request of Owletly''s';

ALTER TABLE pos.sales
  ADD COLUMN late boolean NOT NULL DEFAULT false,
  ADD COLUMN late_entry_id uuid; -- books journal entry restating the closed session's cash (soft)
COMMENT ON COLUMN pos.sales.late IS 'Replayed after its session was closed: recorded in that session, whose cash was restated';

-- GET /v1/pos/sales?late=true: the manager's list of sales synced after their session closed
CREATE INDEX sales_tenant_late_idx ON pos.sales (tenant_id, created_at DESC, id DESC) WHERE late;
