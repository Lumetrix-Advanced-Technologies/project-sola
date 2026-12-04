-- owletly crm: customer refunds (UI review 2026-12-01). crm ignored sales.return.*, so a refunded return left
-- the contact's lifetime value unchanged and the timeline silent. One row per refunded return (the sales
-- return id), so a replayed event never subtracts twice; LTV = delivered totals − refunds of those orders.
CREATE TABLE crm.order_refunds (
  id           uuid PRIMARY KEY,            -- = sales return id (no FK across schemas, D-048)
  tenant_id    uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  order_id     uuid NOT NULL,               -- sales order (crm.order_facts.id)
  refund_minor bigint NOT NULL CHECK (refund_minor >= 0),
  currency     char(3) NOT NULL DEFAULT 'BDT',
  refunded_at  timestamptz NOT NULL,
  created_at   timestamptz NOT NULL
);
SELECT platform.enable_tenant_rls('crm.order_refunds');
CREATE INDEX order_refunds_order_idx ON crm.order_refunds (tenant_id, order_id);
COMMENT ON TABLE crm.order_refunds IS 'Refunds of customer returns (sales.return.refunded); subtracted from contact lifetime value';
