-- owletly sales: orders, lines, status history, payments, returns, number series.
-- Conventions: kb/architecture/data-model.md §3 (tenant_id first after id, forced RLS,
-- tenant-leading indexes, money = bigint minor units + currency, quantities numeric(18,4),
-- enums as text + CHECK, no FKs to other modules' schemas — D-048).

-- Per-tenant human-readable number series ("SO-2026" → next 124 → SO-2026-000124).
-- Allocated inside the business transaction (row lock), so numbers are gapless per series.
CREATE TABLE sales.number_series (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id),
  series      text NOT NULL CHECK (length(series) BETWEEN 1 AND 40),
  next_value  bigint NOT NULL CHECK (next_value >= 1),
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, series)
);
SELECT platform.enable_tenant_rls('sales.number_series');
COMMENT ON TABLE sales.number_series IS 'Per-tenant counters for order (SO-YYYY) and return (RET-YYYY) numbers';

CREATE TABLE sales.orders (
  id                              uuid PRIMARY KEY,
  tenant_id                       uuid NOT NULL REFERENCES platform.tenants(id),
  number                          text NOT NULL,
  status                          text NOT NULL CHECK (status IN ('draft','pending_verification','voice_confirming',
                                    'advance_required','ready_for_dispatch','dispatched','delivered','refused',
                                    'returned','cancelled')),
  channel                         text NOT NULL CHECK (channel IN ('messenger','instagram','whatsapp','live_stream',
                                    'web','pos','manual')),
  contact_id                      uuid,                         -- crm contact (no FK, D-048)
  customer_name                   text NOT NULL DEFAULT '',
  phone_e164                      text,                         -- PII: tenant table only (security.md §6)
  email                           text NOT NULL DEFAULT '',
  shipping_address                jsonb NOT NULL DEFAULT '{}'::jsonb,
  delivery_zone                   text NOT NULL DEFAULT 'outside_dhaka' CHECK (delivery_zone IN ('inside_dhaka','outside_dhaka')),
  payment_method                  text NOT NULL DEFAULT 'cod' CHECK (payment_method IN ('cod','prepaid','partial')),
  payment_provider                text NOT NULL DEFAULT '',      -- bkash | nagad | card | bank | cash | ''
  currency                        char(3) NOT NULL DEFAULT 'BDT',
  vat_inclusive                   boolean NOT NULL DEFAULT true,
  items_total_minor               bigint NOT NULL DEFAULT 0,     -- Σ (qty × unit price − line discount), as priced
  subtotal_minor                  bigint NOT NULL DEFAULT 0,     -- Σ line totals excl. VAT (contract OrderTotals.Subtotal)
  discount_minor                  bigint NOT NULL DEFAULT 0 CHECK (discount_minor >= 0),  -- order-level (manual + voucher)
  manual_discount_minor           bigint NOT NULL DEFAULT 0 CHECK (manual_discount_minor >= 0),
  voucher_discount_minor          bigint NOT NULL DEFAULT 0 CHECK (voucher_discount_minor >= 0),
  delivery_charge_minor           bigint NOT NULL DEFAULT 0 CHECK (delivery_charge_minor >= 0),
  delivery_charge_override_minor  bigint CHECK (delivery_charge_override_minor >= 0),  -- staff override; NULL = computed
  tax_minor                       bigint NOT NULL DEFAULT 0 CHECK (tax_minor >= 0),
  total_minor                     bigint NOT NULL DEFAULT 0 CHECK (total_minor >= 0),
  advance_paid_minor              bigint NOT NULL DEFAULT 0 CHECK (advance_paid_minor >= 0),
  paid_minor                      bigint NOT NULL DEFAULT 0 CHECK (paid_minor >= 0),
  cod_collected_minor             bigint NOT NULL DEFAULT 0 CHECK (cod_collected_minor >= 0),
  risk_score                      int CHECK (risk_score BETWEEN 0 AND 100),
  risk_decision                   text NOT NULL DEFAULT '',
  risk_assessment_id              uuid,
  risk_assessed_at                timestamptz,
  courier                         text NOT NULL DEFAULT '',
  tracking_id                     text NOT NULL DEFAULT '',
  reservation_ref                 text NOT NULL DEFAULT '',
  reservation_status              text NOT NULL DEFAULT 'none' CHECK (reservation_status IN ('none','active','committed',
                                    'released','expired','adopted')),
  source                          jsonb NOT NULL DEFAULT '{}'::jsonb,  -- {conversation_id, live_session_id, ad_id, campaign_id, checkout_link_id, post_id}
  voucher_code                    text NOT NULL DEFAULT '',      -- bearer secret: never put in events/logs
  voucher_redeemed                boolean NOT NULL DEFAULT false,
  voucher_free_delivery           boolean NOT NULL DEFAULT false,
  gift_product_id                 uuid,
  invoice_id                      uuid,                          -- books invoice (from books.invoice.issued)
  invoice_number                  text NOT NULL DEFAULT '',
  notes                           text NOT NULL DEFAULT '',
  has_pre_order                   boolean NOT NULL DEFAULT false,
  idempotency_key                 text,
  cancel_reason                   text NOT NULL DEFAULT '',
  status_reason                   text NOT NULL DEFAULT '',      -- reason of the last transition
  seeded                          boolean NOT NULL DEFAULT false,  -- demo data (owletly seed)
  confirmed_at                    timestamptz,                   -- left draft (contract §7)
  ready_at                        timestamptz,
  dispatched_at                   timestamptz,
  delivered_at                    timestamptz,
  refused_at                      timestamptz,
  returned_at                     timestamptz,
  cancelled_at                    timestamptz,
  created_at                      timestamptz NOT NULL,
  updated_at                      timestamptz NOT NULL,
  version                         int NOT NULL DEFAULT 1 CHECK (version >= 1),
  UNIQUE (tenant_id, number),
  CHECK (total_minor = subtotal_minor - discount_minor + tax_minor + delivery_charge_minor)
);
CREATE UNIQUE INDEX orders_idempotency_uidx ON sales.orders (tenant_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE INDEX orders_tenant_created_idx ON sales.orders (tenant_id, created_at DESC, id DESC);
CREATE INDEX orders_tenant_status_idx ON sales.orders (tenant_id, status, created_at DESC);
CREATE INDEX orders_tenant_contact_idx ON sales.orders (tenant_id, contact_id, created_at DESC) WHERE contact_id IS NOT NULL;
CREATE INDEX orders_tenant_phone_idx ON sales.orders (tenant_id, phone_e164) WHERE phone_e164 IS NOT NULL;
CREATE INDEX orders_tenant_unverified_idx ON sales.orders (tenant_id, status, confirmed_at)
  WHERE status IN ('pending_verification','voice_confirming','advance_required');
CREATE INDEX orders_tenant_reservation_idx ON sales.orders (tenant_id, reservation_ref) WHERE reservation_ref <> '';
SELECT platform.enable_tenant_rls('sales.orders');
COMMENT ON TABLE sales.orders IS 'Sales orders; status follows the contract §7 state machine (sales.order.<status> events)';
COMMENT ON COLUMN sales.orders.subtotal_minor IS 'Contract OrderTotals.Subtotal: Σ line totals excl. VAT; total = subtotal − discount + tax + delivery';
COMMENT ON COLUMN sales.orders.items_total_minor IS 'What the customer saw for the goods: Σ qty × unit price − line discounts (VAT-inclusive when vat_inclusive)';

CREATE TABLE sales.order_lines (
  id                    uuid PRIMARY KEY,
  tenant_id             uuid NOT NULL REFERENCES platform.tenants(id),
  order_id              uuid NOT NULL REFERENCES sales.orders(id),
  position              int NOT NULL CHECK (position >= 1),
  product_id            uuid NOT NULL,                  -- stock product (no FK, D-048); the variant when the product has variants
  parent_product_id     uuid,                           -- the variant's template product (catalog Product.ParentID), NULL otherwise
  sku                   text NOT NULL DEFAULT '',
  name                  text NOT NULL DEFAULT '',
  attributes            jsonb NOT NULL DEFAULT '{}'::jsonb,
  qty                   numeric(18,4) NOT NULL CHECK (qty > 0),
  currency              char(3) NOT NULL DEFAULT 'BDT',
  unit_price_minor      bigint NOT NULL CHECK (unit_price_minor >= 0),
  unit_cost_minor       bigint CHECK (unit_cost_minor >= 0),   -- from the catalog at confirm, when it exposes cost
  discount_minor        bigint NOT NULL DEFAULT 0 CHECK (discount_minor >= 0),        -- line discount (total, not per unit)
  order_discount_minor  bigint NOT NULL DEFAULT 0 CHECK (order_discount_minor >= 0),  -- allocated share of the order discount
  tax_rate_bp           int NOT NULL DEFAULT 0 CHECK (tax_rate_bp BETWEEN 0 AND 10000),
  tax_minor             bigint NOT NULL DEFAULT 0 CHECK (tax_minor >= 0),
  amount_minor          bigint NOT NULL CHECK (amount_minor >= 0),      -- qty × unit price − line discount
  line_total_minor      bigint NOT NULL CHECK (line_total_minor >= 0),  -- contract OrderLine.LineTotal (excl. VAT)
  price_rule            text NOT NULL DEFAULT 'base',
  pre_order             boolean NOT NULL DEFAULT false,
  tracked               boolean NOT NULL DEFAULT true,
  warehouse_id          uuid,
  note                  text NOT NULL DEFAULT '',
  created_at            timestamptz NOT NULL,
  UNIQUE (tenant_id, order_id, position)
);
CREATE INDEX order_lines_tenant_order_idx ON sales.order_lines (tenant_id, order_id, position);
CREATE INDEX order_lines_tenant_product_idx ON sales.order_lines (tenant_id, product_id);
SELECT platform.enable_tenant_rls('sales.order_lines');

CREATE TABLE sales.order_status_history (
  id           uuid PRIMARY KEY,
  tenant_id    uuid NOT NULL REFERENCES platform.tenants(id),
  order_id     uuid NOT NULL REFERENCES sales.orders(id),
  from_status  text,                                   -- NULL for creation
  to_status    text NOT NULL,
  reason       text NOT NULL DEFAULT '',
  actor_type   text NOT NULL DEFAULT 'system',
  actor_id     text NOT NULL DEFAULT '',
  actor_name   text NOT NULL DEFAULT '',
  forced       boolean NOT NULL DEFAULT false,         -- sales.force_transition (guard bypassed)
  at           timestamptz NOT NULL
);
CREATE INDEX order_status_history_tenant_order_idx ON sales.order_status_history (tenant_id, order_id, at, id);
SELECT platform.enable_tenant_rls('sales.order_status_history');

-- Money received against an order (advance fees, prepayments, recorded payments), de-duplicated per source.
CREATE TABLE sales.order_payments (
  id               uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL REFERENCES platform.tenants(id),
  order_id         uuid NOT NULL REFERENCES sales.orders(id),
  kind             text NOT NULL CHECK (kind IN ('prepaid','advance','payment')),
  dedupe_key       text NOT NULL,
  method           text NOT NULL DEFAULT '',
  reference        text NOT NULL DEFAULT '',
  amount_minor     bigint NOT NULL CHECK (amount_minor > 0),
  currency         char(3) NOT NULL DEFAULT 'BDT',
  source_event_id  uuid,
  received_at      timestamptz NOT NULL,
  created_at       timestamptz NOT NULL,
  UNIQUE (tenant_id, dedupe_key)
);
CREATE INDEX order_payments_tenant_order_idx ON sales.order_payments (tenant_id, order_id);
SELECT platform.enable_tenant_rls('sales.order_payments');

CREATE TABLE sales.returns (
  id                uuid PRIMARY KEY,
  tenant_id         uuid NOT NULL REFERENCES platform.tenants(id),
  number            text NOT NULL,
  order_id          uuid NOT NULL REFERENCES sales.orders(id),
  state             text NOT NULL CHECK (state IN ('requested','received','refunded','rejected')),
  origin            text NOT NULL DEFAULT 'customer' CHECK (origin IN ('customer','courier')),
  reason            text NOT NULL DEFAULT '',
  restock           boolean NOT NULL DEFAULT true,
  currency          char(3) NOT NULL DEFAULT 'BDT',
  refund_minor      bigint NOT NULL DEFAULT 0 CHECK (refund_minor >= 0),
  notes             text NOT NULL DEFAULT '',
  rejection_reason  text NOT NULL DEFAULT '',
  requested_at      timestamptz NOT NULL,
  received_at       timestamptz,
  refunded_at       timestamptz,
  rejected_at       timestamptz,
  created_at        timestamptz NOT NULL,
  updated_at        timestamptz NOT NULL,
  version           int NOT NULL DEFAULT 1 CHECK (version >= 1),
  UNIQUE (tenant_id, number)
);
CREATE INDEX returns_tenant_created_idx ON sales.returns (tenant_id, created_at DESC, id DESC);
CREATE INDEX returns_tenant_order_idx ON sales.returns (tenant_id, order_id);
CREATE UNIQUE INDEX returns_courier_once_uidx ON sales.returns (tenant_id, order_id) WHERE origin = 'courier';
SELECT platform.enable_tenant_rls('sales.returns');
COMMENT ON TABLE sales.returns IS 'Returns: customer RMAs on delivered orders and courier returns (order → returned)';

CREATE TABLE sales.return_lines (
  id             uuid PRIMARY KEY,
  tenant_id      uuid NOT NULL REFERENCES platform.tenants(id),
  return_id      uuid NOT NULL REFERENCES sales.returns(id),
  order_line_id  uuid NOT NULL REFERENCES sales.order_lines(id),
  product_id     uuid NOT NULL,
  sku            text NOT NULL DEFAULT '',
  name           text NOT NULL DEFAULT '',
  qty            numeric(18,4) NOT NULL CHECK (qty > 0),
  currency       char(3) NOT NULL DEFAULT 'BDT',
  refund_minor   bigint NOT NULL DEFAULT 0 CHECK (refund_minor >= 0),
  UNIQUE (tenant_id, return_id, order_line_id)
);
CREATE INDEX return_lines_tenant_line_idx ON sales.return_lines (tenant_id, order_line_id);
SELECT platform.enable_tenant_rls('sales.return_lines');

-- Other modules' per-tenant enablement, mirrored from ops.module.enabled / ops.module.disabled
-- (business modules cannot read platform.tenant_modules). Used for verification_mode = shield:
-- when shield is disabled for the tenant, confirmed orders are auto-approved. No row = enabled.
CREATE TABLE sales.peer_modules (
  id               uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL REFERENCES platform.tenants(id),
  module_id        text NOT NULL CHECK (length(module_id) BETWEEN 1 AND 40),
  enabled          boolean NOT NULL,
  changed_at       timestamptz NOT NULL,   -- event occurred_at; older events are ignored
  source_event_id  uuid,
  UNIQUE (tenant_id, module_id)
);
SELECT platform.enable_tenant_rls('sales.peer_modules');
