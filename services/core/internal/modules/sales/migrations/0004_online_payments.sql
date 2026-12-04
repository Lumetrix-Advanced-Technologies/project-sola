-- owletly sales: online payments (ADR-0021). Money captured and refunded through the payments module is recorded in
-- sales.order_payments under "payments:*" dedupe keys (no schema change); this table tracks the refunds sales asks
-- payments for when a return of an order paid online is refunded (job sales.refund_online_payment).

CREATE TABLE sales.online_refunds (
  id                    uuid PRIMARY KEY,
  tenant_id             uuid NOT NULL REFERENCES platform.tenants(id),
  return_id             uuid NOT NULL REFERENCES sales.returns(id),
  attempt_id            uuid NOT NULL,             -- payments attempt (no FK across schemas, D-048)
  amount_minor          bigint NOT NULL CHECK (amount_minor > 0),
  currency              char(3) NOT NULL,
  refunded_before_minor bigint NOT NULL DEFAULT 0 CHECK (refunded_before_minor >= 0),
  refund_id             uuid,                      -- payments refund id once payments answered
  status                text NOT NULL CHECK (status IN ('requested','pending','succeeded','failed')),
  error                 text NOT NULL DEFAULT '',
  created_at            timestamptz NOT NULL,
  updated_at            timestamptz NOT NULL,
  UNIQUE (tenant_id, return_id, attempt_id)
);
CREATE INDEX online_refunds_tenant_return_idx ON sales.online_refunds (tenant_id, return_id);
SELECT platform.enable_tenant_rls('sales.online_refunds');
COMMENT ON TABLE sales.online_refunds IS 'Refunds of returns paid back through payments (one per return and attempt); requested rows are settled by reading the attempt on retry';
