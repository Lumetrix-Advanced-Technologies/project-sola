-- owletly checkout: pay-first checkout (online prepayment through the payments module, ADR-0021 Flow B).
-- One row per order a customer chose to pay online from a checkout link: the order is created as a DRAFT holding
-- its stock, the customer pays on the provider's hosted page, and payments.payment.captured confirms the order.
-- Attempts themselves live in payments (no card data, no PII here); this row is checkout's state machine:
--   awaiting_payment → paid | failed | cod_fallback | needs_review | cancelled;  failed → awaiting_payment (retry)
-- Conventions: kb/architecture/data-model.md §3 (forced RLS, no FKs to other modules' schemas — D-048).

CREATE TABLE checkout.online_payments (
  id               uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL REFERENCES platform.tenants(id),
  link_id          uuid NOT NULL REFERENCES checkout.links(id),
  order_id         uuid NOT NULL,                           -- sales order (draft until paid)
  provider         text NOT NULL CHECK (provider ~ '^[a-z][a-z0-9_]{0,30}$'),
  method           text NOT NULL CHECK (method ~ '^[a-z][a-z0-9_]{0,30}$'), -- countrypack checkout method (bkash, card)
  reservation_ref  text NOT NULL DEFAULT '',                -- stock hold of the order ('' = none)
  own_reservation  boolean NOT NULL DEFAULT false,          -- checkout made the hold (else a live lock's)
  amount_minor     bigint NOT NULL CHECK (amount_minor > 0),
  currency         char(3) NOT NULL,
  state            text NOT NULL CHECK (state IN ('awaiting_payment', 'paid', 'failed', 'cod_fallback', 'needs_review', 'cancelled')),
  attempt_no       integer NOT NULL DEFAULT 0 CHECK (attempt_no >= 0), -- number of the current attempt (idempotency key)
  attempt_id       uuid,                                    -- payments attempt id of attempt_no once created
  paid_attempt_id  uuid,
  failure_code     text NOT NULL DEFAULT '',
  return_url       text NOT NULL,                           -- the order's tracking page (where the provider sends the customer back)
  created_at       timestamptz NOT NULL,
  updated_at       timestamptz NOT NULL,
  paid_at          timestamptz,
  confirmed_at     timestamptz,
  UNIQUE (tenant_id, order_id)
);
SELECT platform.enable_tenant_rls('checkout.online_payments');
CREATE INDEX online_payments_link_idx ON checkout.online_payments (tenant_id, link_id);
CREATE INDEX online_payments_state_idx ON checkout.online_payments (tenant_id, state, updated_at);
COMMENT ON TABLE checkout.online_payments IS 'Pay-first checkout orders: the draft order waiting for its online prepayment (state machine in checkout.md §3.5)';

ALTER TABLE checkout.submissions DROP CONSTRAINT IF EXISTS submissions_payment_method_len;
ALTER TABLE checkout.submissions ADD CONSTRAINT submissions_payment_method_len CHECK (payment_method IS NULL OR length(payment_method) <= 40);
