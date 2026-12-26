-- owletly pos: the number of the receipt a till printed before the server answered (public beta, track B4 review).
--
-- An offline sale's receipt carries a provisional number composed on the till (<code>-P<device>-00001; pos.md §12).
-- The sale keeps it, its receipt shows it beside the real number, and GET /v1/pos/sales?number= finds the sale by it,
-- so the receipt a customer holds always leads to the sale in the books. Existing rows had none.
ALTER TABLE pos.sales
  ADD COLUMN provisional_number text NOT NULL DEFAULT ''
    CONSTRAINT sales_provisional_number_ck CHECK (length(provisional_number) <= 40);
COMMENT ON COLUMN pos.sales.provisional_number IS 'The number of the provisional receipt the till printed offline ('''' when none)';

-- GET /v1/pos/sales?number=: a receipt's number, provisional or not, or the order's (exact, any case)
CREATE INDEX sales_tenant_number_idx ON pos.sales (tenant_id, lower(number));
CREATE INDEX sales_tenant_provisional_idx ON pos.sales (tenant_id, lower(provisional_number)) WHERE provisional_number <> '';
