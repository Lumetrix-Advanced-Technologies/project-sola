-- owletly pos: registers, cash sessions, counter sales and their payments, counter returns and cash movements
-- (public beta, track B3; kb/architecture/modules/pos.md §4).
--
-- Conventions (kb/architecture/data-model.md §3): tenant_id right after the key, forced RLS on every table, money as
-- bigint minor units with the currency, no DB-side now() (every timestamp comes from the application clock). Ids of
-- other modules (branch, warehouse, order, contact, product, user, journal entry, books payment, sales return) are
-- soft references: no foreign key leaves schema pos (contract §4 rule 2).
--
-- A counter sale is a sales order (channel pos) rung up through the Orders port: stock, COGS, revenue and VAT post
-- as for every order. pos keeps what the till needs on top of it: who sold it at which register in which cash
-- session, how it was paid (record-only: Owletly never initiates, holds or settles a counter payment, D-587 / D-1679)
-- and the change given back.

-- ---------------------------------------------------------------------------------------------------
-- registers: a till of a branch, selling from the branch's default warehouse
-- ---------------------------------------------------------------------------------------------------
CREATE TABLE pos.registers (
  id              uuid        PRIMARY KEY,
  tenant_id       uuid        NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  branch_id       uuid        NOT NULL, -- stock.branches (soft)
  warehouse_id    uuid        NOT NULL, -- the branch's default warehouse when the register was created (soft)
  code            text        NOT NULL CHECK (code ~ '^[A-Z0-9][A-Z0-9_-]{0,31}$'),
  name            text        NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  receipt_header  text        NOT NULL DEFAULT '' CHECK (length(receipt_header) <= 500),
  receipt_footer  text        NOT NULL DEFAULT '' CHECK (length(receipt_footer) <= 500),
  -- sell past the stock on hand (the sale is recorded oversold and flagged to the manager, D-1680)
  allow_negative  boolean     NOT NULL DEFAULT false,
  payment_methods text[]      NOT NULL DEFAULT '{cash,merchant_bkash_qr,merchant_card_terminal}'
    CHECK (cardinality(payment_methods) >= 1
      AND payment_methods <@ ARRAY['cash', 'merchant_bkash_qr', 'merchant_card_terminal', 'merchant_nagad']::text[]),
  next_sale_no    bigint      NOT NULL DEFAULT 1 CHECK (next_sale_no >= 1), -- receipt numbers, gapless per register
  version         int         NOT NULL DEFAULT 1,
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  archived_at     timestamptz,
  CONSTRAINT registers_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT registers_tenant_code_uq UNIQUE (tenant_id, code)
);
CREATE INDEX registers_tenant_branch_idx ON pos.registers (tenant_id, branch_id, code);
SELECT platform.enable_tenant_rls('pos.registers');
COMMENT ON TABLE pos.registers IS 'POS tills: one branch each, selling from the branch''s default warehouse';

-- ---------------------------------------------------------------------------------------------------
-- sessions: a cashier's shift on a register, from the opening float to the counted cash
-- ---------------------------------------------------------------------------------------------------
CREATE TABLE pos.sessions (
  id                  uuid        PRIMARY KEY,
  tenant_id           uuid        NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  register_id         uuid        NOT NULL,
  branch_id           uuid        NOT NULL, -- the register's (denormalised for branch-scoped lists)
  status              text        NOT NULL CHECK (status IN ('open', 'closed')),
  currency            char(3)     NOT NULL,
  opening_float_minor bigint      NOT NULL CHECK (opening_float_minor >= 0),
  opened_by           uuid,
  opened_by_name      text        NOT NULL DEFAULT '' CHECK (length(opened_by_name) <= 200),
  opened_at           timestamptz NOT NULL,
  closed_by           uuid,
  closed_by_name      text        NOT NULL DEFAULT '' CHECK (length(closed_by_name) <= 200),
  closed_at           timestamptz,
  expected_cash_minor bigint,     -- float + cash sales − cash refunds + paid in − paid out, at the close
  counted_cash_minor  bigint      CHECK (counted_cash_minor >= 0),
  variance_minor      bigint,     -- counted − expected (negative = short)
  close_note          text        NOT NULL DEFAULT '' CHECK (length(close_note) <= 1000),
  variance_entry_id   uuid,       -- books journal entry of the variance (soft)
  created_at          timestamptz NOT NULL,
  updated_at          timestamptz NOT NULL,
  CONSTRAINT sessions_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT sessions_register_fk FOREIGN KEY (tenant_id, register_id) REFERENCES pos.registers (tenant_id, id),
  CONSTRAINT sessions_closed_ck CHECK ((status = 'open') = (closed_at IS NULL)
    AND (status = 'open' OR (counted_cash_minor IS NOT NULL AND expected_cash_minor IS NOT NULL AND variance_minor IS NOT NULL)))
);
CREATE UNIQUE INDEX sessions_one_open_uq ON pos.sessions (tenant_id, register_id) WHERE status = 'open';
CREATE INDEX sessions_tenant_register_idx ON pos.sessions (tenant_id, register_id, opened_at DESC, id DESC);
CREATE INDEX sessions_tenant_branch_idx ON pos.sessions (tenant_id, branch_id, opened_at DESC, id DESC);
SELECT platform.enable_tenant_rls('pos.sessions');

-- ---------------------------------------------------------------------------------------------------
-- sales: one counter sale = one sales order (channel pos, delivered at once)
-- ---------------------------------------------------------------------------------------------------
CREATE TABLE pos.sales (
  id                   uuid        PRIMARY KEY,
  tenant_id            uuid        NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  register_id          uuid        NOT NULL,
  session_id           uuid        NOT NULL,
  branch_id            uuid        NOT NULL,
  warehouse_id         uuid        NOT NULL,
  client_id            text        NOT NULL CHECK (length(client_id) BETWEEN 1 AND 100), -- the till's id: a replay returns this sale
  number               text        NOT NULL CHECK (length(number) BETWEEN 1 AND 60),     -- receipt number, <register code>-000001
  order_id             uuid        NOT NULL, -- sales.orders (soft)
  order_number         text        NOT NULL DEFAULT '',
  contact_id           uuid,        -- the crm contact; the customer's name and phone stay on the order (sales erases them)
  currency             char(3)     NOT NULL,
  subtotal_minor       bigint      NOT NULL,
  discount_minor       bigint      NOT NULL DEFAULT 0,
  tax_minor            bigint      NOT NULL DEFAULT 0,
  total_minor          bigint      NOT NULL CHECK (total_minor >= 0),
  paid_minor           bigint      NOT NULL CHECK (paid_minor >= 0),     -- applied to the sale (= total)
  tendered_minor       bigint      NOT NULL CHECK (tendered_minor >= 0), -- handed over (cash before change)
  change_minor         bigint      NOT NULL DEFAULT 0 CHECK (change_minor >= 0),
  refunded_minor       bigint      NOT NULL DEFAULT 0 CHECK (refunded_minor >= 0),
  oversold             boolean     NOT NULL DEFAULT false, -- sold past the stock (allow_negative), for the manager
  oversold_product_ids uuid[]      NOT NULL DEFAULT '{}',
  cashier_id           uuid,
  cashier_name         text        NOT NULL DEFAULT '' CHECK (length(cashier_name) <= 200),
  notes                text        NOT NULL DEFAULT '' CHECK (length(notes) <= 1000),
  sold_at              timestamptz NOT NULL, -- the till's clock
  created_at           timestamptz NOT NULL,
  CONSTRAINT sales_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT sales_register_client_uq UNIQUE (tenant_id, register_id, client_id),
  CONSTRAINT sales_register_number_uq UNIQUE (tenant_id, register_id, number),
  CONSTRAINT sales_session_fk FOREIGN KEY (tenant_id, session_id) REFERENCES pos.sessions (tenant_id, id),
  CONSTRAINT sales_register_fk FOREIGN KEY (tenant_id, register_id) REFERENCES pos.registers (tenant_id, id)
);
CREATE INDEX sales_tenant_session_idx ON pos.sales (tenant_id, session_id, created_at, id);
CREATE INDEX sales_tenant_branch_idx ON pos.sales (tenant_id, branch_id, created_at DESC, id DESC);
CREATE INDEX sales_tenant_order_idx ON pos.sales (tenant_id, order_id);
SELECT platform.enable_tenant_rls('pos.sales');

CREATE TABLE pos.sale_lines (
  id               uuid          PRIMARY KEY,
  tenant_id        uuid          NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  sale_id          uuid          NOT NULL,
  position         int           NOT NULL CHECK (position >= 1),
  product_id       uuid          NOT NULL,
  sku              text          NOT NULL DEFAULT '',
  name             text          NOT NULL DEFAULT '',
  qty              numeric(18,4) NOT NULL CHECK (qty > 0),
  unit_price_minor bigint        NOT NULL,
  discount_minor   bigint        NOT NULL DEFAULT 0,
  line_total_minor bigint        NOT NULL, -- after discount, as the order prices it (VAT as the workspace prices)
  tax_rate_bp      bigint        NOT NULL DEFAULT 0,
  tax_minor        bigint        NOT NULL DEFAULT 0,
  CONSTRAINT sale_lines_sale_fk FOREIGN KEY (tenant_id, sale_id) REFERENCES pos.sales (tenant_id, id) ON DELETE CASCADE,
  CONSTRAINT sale_lines_position_uq UNIQUE (tenant_id, sale_id, position)
);
SELECT platform.enable_tenant_rls('pos.sale_lines');

-- ---------------------------------------------------------------------------------------------------
-- returns: a counter return (a sales return, received and refunded at once) and the till's refund
-- ---------------------------------------------------------------------------------------------------
CREATE TABLE pos.returns (
  id              uuid        PRIMARY KEY,
  tenant_id       uuid        NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  sale_id         uuid        NOT NULL,
  register_id     uuid        NOT NULL, -- where the money went back (may differ from the sale's)
  session_id      uuid        NOT NULL,
  branch_id       uuid        NOT NULL,
  client_id       text        NOT NULL CHECK (length(client_id) BETWEEN 1 AND 100),
  sales_return_id uuid        NOT NULL, -- sales.returns (soft)
  return_number   text        NOT NULL DEFAULT '',
  currency        char(3)     NOT NULL,
  refund_minor    bigint      NOT NULL CHECK (refund_minor >= 0),
  refund_method   text        NOT NULL CHECK (refund_method IN ('cash', 'merchant_bkash_qr', 'merchant_card_terminal', 'merchant_nagad')),
  restock         boolean     NOT NULL,
  reason          text        NOT NULL DEFAULT '' CHECK (length(reason) <= 500),
  lines           jsonb       NOT NULL DEFAULT '[]'::jsonb, -- [{product_id, qty}]
  cashier_id      uuid,
  cashier_name    text        NOT NULL DEFAULT '' CHECK (length(cashier_name) <= 200),
  created_at      timestamptz NOT NULL,
  CONSTRAINT returns_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT returns_register_client_uq UNIQUE (tenant_id, register_id, client_id),
  CONSTRAINT returns_sale_fk FOREIGN KEY (tenant_id, sale_id) REFERENCES pos.sales (tenant_id, id),
  CONSTRAINT returns_session_fk FOREIGN KEY (tenant_id, session_id) REFERENCES pos.sessions (tenant_id, id)
);
CREATE INDEX returns_tenant_sale_idx ON pos.returns (tenant_id, sale_id, created_at);
CREATE INDEX returns_tenant_session_idx ON pos.returns (tenant_id, session_id, created_at);
SELECT platform.enable_tenant_rls('pos.returns');

-- ---------------------------------------------------------------------------------------------------
-- payments: money taken at the till (kind payment) or paid back (kind refund), record-only
-- ---------------------------------------------------------------------------------------------------
CREATE TABLE pos.payments (
  id               uuid        PRIMARY KEY,
  tenant_id        uuid        NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  sale_id          uuid        NOT NULL,
  return_id        uuid,       -- kind refund: the counter return
  refund_of        uuid,       -- kind refund: the payment of the sale it pays back
  session_id       uuid        NOT NULL,
  register_id      uuid        NOT NULL,
  position         int         NOT NULL CHECK (position >= 1),
  kind             text        NOT NULL CHECK (kind IN ('payment', 'refund')),
  method           text        NOT NULL CHECK (method IN ('cash', 'merchant_bkash_qr', 'merchant_card_terminal', 'merchant_nagad')),
  currency         char(3)     NOT NULL,
  amount_minor     bigint      NOT NULL CHECK (amount_minor > 0), -- applied (cash: after the change)
  tendered_minor   bigint      NOT NULL CHECK (tendered_minor >= amount_minor),
  reference        text        NOT NULL DEFAULT '' CHECK (length(reference) <= 100), -- bKash TrxID, card approval code
  books_method     text        NOT NULL, -- the books payment method (cash, bkash, card, nagad)
  books_ref        text        NOT NULL, -- the books payment reference (pos:<sale>:<n>): idempotency and refunds
  books_payment_id uuid,       -- books.payments (soft)
  created_at       timestamptz NOT NULL,
  CONSTRAINT payments_sale_fk FOREIGN KEY (tenant_id, sale_id) REFERENCES pos.sales (tenant_id, id),
  CONSTRAINT payments_session_fk FOREIGN KEY (tenant_id, session_id) REFERENCES pos.sessions (tenant_id, id),
  CONSTRAINT payments_return_fk FOREIGN KEY (tenant_id, return_id) REFERENCES pos.returns (tenant_id, id),
  CONSTRAINT payments_kind_ck CHECK ((kind = 'refund') = (return_id IS NOT NULL) AND (kind = 'refund') = (refund_of IS NOT NULL)),
  CONSTRAINT payments_books_ref_uq UNIQUE (tenant_id, books_method, books_ref)
);
CREATE INDEX payments_tenant_session_idx ON pos.payments (tenant_id, session_id, kind, method);
CREATE INDEX payments_tenant_sale_idx ON pos.payments (tenant_id, sale_id, position);
SELECT platform.enable_tenant_rls('pos.payments');

-- ---------------------------------------------------------------------------------------------------
-- cash_movements: cash paid into or out of the till during a session, with a reason
-- ---------------------------------------------------------------------------------------------------
CREATE TABLE pos.cash_movements (
  id              uuid        PRIMARY KEY,
  tenant_id       uuid        NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  session_id      uuid        NOT NULL,
  register_id     uuid        NOT NULL,
  branch_id       uuid        NOT NULL,
  kind            text        NOT NULL CHECK (kind IN ('in', 'out')),
  currency        char(3)     NOT NULL,
  amount_minor    bigint      NOT NULL CHECK (amount_minor > 0),
  reason          text        NOT NULL CHECK (length(reason) BETWEEN 1 AND 200),
  account_code    text        NOT NULL DEFAULT '' CHECK (length(account_code) <= 20), -- '' = within cash in hand, not posted
  entry_id        uuid,       -- books journal entry when account_code is set (soft)
  created_by      uuid,
  created_by_name text        NOT NULL DEFAULT '' CHECK (length(created_by_name) <= 200),
  created_at      timestamptz NOT NULL,
  CONSTRAINT cash_movements_session_fk FOREIGN KEY (tenant_id, session_id) REFERENCES pos.sessions (tenant_id, id)
);
CREATE INDEX cash_movements_tenant_session_idx ON pos.cash_movements (tenant_id, session_id, created_at, id);
SELECT platform.enable_tenant_rls('pos.cash_movements');
