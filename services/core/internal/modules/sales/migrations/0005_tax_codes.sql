-- owletly sales: country-locked tax (2026-12-02, taxpack). Each order line keeps the regime's rate code it was priced
-- with (VAT15, VAT7_5, GST10, VATEX, GST_FREE, NO_TAX …), so Australian orders never read "VAT". Rows priced before
-- this migration keep '' and are labelled from their rate (VAT<n>) as before. Forward-only.
ALTER TABLE sales.order_lines
  ADD COLUMN tax_code text NOT NULL DEFAULT '' CHECK (tax_code ~ '^[A-Z0-9_.]{0,20}$');
COMMENT ON COLUMN sales.order_lines.tax_code IS 'taxpack regime rate code the line was priced with ('''' = legacy row: VAT<rate>)';
