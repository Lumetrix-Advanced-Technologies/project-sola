-- owletly pos: a counter return paid back by more than one method, and the manager's list of oversold sales (public
-- beta, track B3 review). A sale taken by card and cash is paid back by both (pos.md §3): returns.refund_method is
-- then 'split' and the refund payments (pos.payments, kind refund, return_id) hold each method's part. Existing rows
-- keep their single method.
ALTER TABLE pos.returns DROP CONSTRAINT returns_refund_method_check;
ALTER TABLE pos.returns ADD CONSTRAINT returns_refund_method_check
  CHECK (refund_method IN ('cash', 'merchant_bkash_qr', 'merchant_card_terminal', 'merchant_nagad', 'split'));
COMMENT ON COLUMN pos.returns.refund_method IS 'The method the refund went back by, or split (the refund payments hold each part)';

-- GET /v1/pos/sales?oversold=true: the sales sold past the stock, newest first (flagged to the manager, D-1680)
CREATE INDEX sales_tenant_oversold_idx ON pos.sales (tenant_id, created_at DESC, id DESC) WHERE oversold;
