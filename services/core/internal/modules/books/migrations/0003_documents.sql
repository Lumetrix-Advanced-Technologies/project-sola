-- owletly books: invoices, credit notes, vendor bills, payments, allocations, bank statements. Forward-only.

CREATE TABLE books.invoices (
  id                uuid PRIMARY KEY,
  tenant_id         uuid NOT NULL REFERENCES platform.tenants(id),
  company_id        uuid NOT NULL,
  kind              text NOT NULL CHECK (kind IN ('out_invoice','out_refund','in_invoice','in_refund')),
  number            text, -- assigned when posted (gapless: INV/2026/000045, RINV/…, BILL/…, RBILL/…)
  state             text NOT NULL DEFAULT 'draft'
                    CHECK (state IN ('draft','posted','partial','paid','credited','cancelled')),
  contact_id        uuid, -- crm contact (customers); no FK across schemas (D-048)
  supplier_id       uuid, -- stock supplier (vendor bills)
  partner_name      text NOT NULL DEFAULT '' CHECK (length(partner_name) <= 200),
  order_id          uuid, -- sales order (no FK)
  order_number      text NOT NULL DEFAULT '',
  origin_invoice_id uuid, -- credit note → the invoice it credits
  issue_date        date NOT NULL,
  due_date          date NOT NULL,
  currency          char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  fx_rate           numeric(18,8) NOT NULL DEFAULT 1 CHECK (fx_rate > 0),
  tax_inclusive     boolean NOT NULL DEFAULT false,
  subtotal_minor    bigint NOT NULL DEFAULT 0 CHECK (subtotal_minor >= 0), -- Σ line net (after discounts, excl. tax)
  discount_minor    bigint NOT NULL DEFAULT 0 CHECK (discount_minor >= 0), -- Σ line discounts (informational)
  tax_minor         bigint NOT NULL DEFAULT 0 CHECK (tax_minor >= 0),
  total_minor       bigint NOT NULL DEFAULT 0 CHECK (total_minor >= 0),
  amount_paid_minor bigint NOT NULL DEFAULT 0, -- Σ active allocations (payments + credit notes)
  ref               text NOT NULL DEFAULT '' CHECK (length(ref) <= 200), -- customer PO / vendor bill number
  notes             text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  source_module     text NOT NULL DEFAULT 'books',
  source_ref        text, -- idempotency key, e.g. order:<id>:invoice
  entry_id          uuid,
  receivable_account_id uuid, -- the AR/AP account the entry used (settlements reconcile against it)
  posted_at         timestamptz,
  cancelled_at      timestamptz,
  cancel_reason     text NOT NULL DEFAULT '',
  created_by        text NOT NULL DEFAULT '',
  created_at        timestamptz NOT NULL,
  updated_at        timestamptz NOT NULL,
  version           int NOT NULL DEFAULT 1,
  CONSTRAINT invoices_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT invoices_number_uq UNIQUE (tenant_id, company_id, number),
  CONSTRAINT invoices_source_uq UNIQUE (tenant_id, source_module, source_ref),
  CONSTRAINT invoices_company_fk FOREIGN KEY (tenant_id, company_id) REFERENCES books.companies (tenant_id, id),
  CONSTRAINT invoices_entry_fk FOREIGN KEY (tenant_id, entry_id) REFERENCES books.journal_entries (tenant_id, id),
  CONSTRAINT invoices_receivable_fk FOREIGN KEY (tenant_id, receivable_account_id) REFERENCES books.accounts (tenant_id, id),
  CONSTRAINT invoices_origin_fk FOREIGN KEY (tenant_id, origin_invoice_id) REFERENCES books.invoices (tenant_id, id),
  CONSTRAINT invoices_totals CHECK (total_minor = subtotal_minor + tax_minor),
  CONSTRAINT invoices_paid_range CHECK (amount_paid_minor BETWEEN 0 AND total_minor),
  CONSTRAINT invoices_due_after_issue CHECK (due_date >= issue_date),
  CONSTRAINT invoices_posted_has_number CHECK (state IN ('draft','cancelled') OR (number IS NOT NULL AND entry_id IS NOT NULL))
);
CREATE INDEX invoices_list_idx ON books.invoices (tenant_id, company_id, issue_date DESC, id DESC);
CREATE INDEX invoices_order_idx ON books.invoices (tenant_id, order_id) WHERE order_id IS NOT NULL;
CREATE INDEX invoices_contact_idx ON books.invoices (tenant_id, contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX invoices_open_idx ON books.invoices (tenant_id, company_id, kind, due_date) WHERE state IN ('posted','partial');
SELECT platform.enable_tenant_rls('books.invoices');

CREATE TABLE books.invoice_lines (
  id               uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL REFERENCES platform.tenants(id),
  invoice_id       uuid NOT NULL,
  line_no          int  NOT NULL CHECK (line_no >= 1),
  kind             text NOT NULL DEFAULT 'product' CHECK (kind IN ('product','service','delivery','other')),
  product_id       uuid,
  sku              text NOT NULL DEFAULT '',
  description      text NOT NULL DEFAULT '' CHECK (length(description) <= 500),
  qty              numeric(18,4) NOT NULL CHECK (qty > 0),
  unit_price_minor bigint NOT NULL CHECK (unit_price_minor >= 0), -- as entered (gross when tax_inclusive)
  discount_minor   bigint NOT NULL DEFAULT 0 CHECK (discount_minor >= 0), -- line total discount
  tax_id           uuid,
  tax_rate_bps     int NOT NULL DEFAULT 0 CHECK (tax_rate_bps BETWEEN 0 AND 10000),
  account_id       uuid NOT NULL, -- revenue/expense/inventory/GRNI account
  net_minor        bigint NOT NULL CHECK (net_minor >= 0),
  tax_minor        bigint NOT NULL CHECK (tax_minor >= 0),
  total_minor      bigint NOT NULL CHECK (total_minor >= 0),
  unit_cost_minor  bigint CHECK (unit_cost_minor IS NULL OR unit_cost_minor >= 0), -- COGS snapshot (orders)
  created_at       timestamptz NOT NULL,
  CONSTRAINT invoice_lines_total CHECK (total_minor = net_minor + tax_minor),
  CONSTRAINT invoice_lines_no_uq UNIQUE (tenant_id, invoice_id, line_no),
  CONSTRAINT invoice_lines_invoice_fk FOREIGN KEY (tenant_id, invoice_id) REFERENCES books.invoices (tenant_id, id),
  CONSTRAINT invoice_lines_account_fk FOREIGN KEY (tenant_id, account_id) REFERENCES books.accounts (tenant_id, id),
  CONSTRAINT invoice_lines_tax_fk FOREIGN KEY (tenant_id, tax_id) REFERENCES books.taxes (tenant_id, id)
);
CREATE INDEX invoice_lines_invoice_idx ON books.invoice_lines (tenant_id, invoice_id, line_no);
SELECT platform.enable_tenant_rls('books.invoice_lines');

-- Posted invoices are frozen: lines can only change while the invoice is a draft; header money/identity
-- columns are fixed after posting (state, amount_paid and cancellation fields may still move).
CREATE OR REPLACE FUNCTION books.invoice_line_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
  v_state text;
  v_inv   uuid;
BEGIN
  v_inv := CASE WHEN TG_OP = 'DELETE' THEN OLD.invoice_id ELSE NEW.invoice_id END;
  SELECT state INTO v_state FROM books.invoices WHERE id = v_inv;
  IF v_state IS DISTINCT FROM 'draft' THEN
    RAISE EXCEPTION USING ERRCODE = 'BK005', MESSAGE = format('invoice lines are frozen once the invoice is %s', v_state);
  END IF;
  IF TG_OP = 'DELETE' THEN
    RETURN OLD;
  END IF;
  RETURN NEW;
END
$$;
CREATE TRIGGER invoice_lines_guard BEFORE INSERT OR UPDATE OR DELETE ON books.invoice_lines
  FOR EACH ROW EXECUTE FUNCTION books.invoice_line_guard();

CREATE OR REPLACE FUNCTION books.invoice_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' THEN
    IF OLD.state <> 'draft' THEN
      RAISE EXCEPTION USING ERRCODE = 'BK005', MESSAGE = format('invoice %s is %s and cannot be deleted', OLD.number, OLD.state);
    END IF;
    RETURN OLD;
  END IF;
  IF OLD.state <> 'draft' AND (
       NEW.kind IS DISTINCT FROM OLD.kind OR NEW.number IS DISTINCT FROM OLD.number OR
       NEW.company_id IS DISTINCT FROM OLD.company_id OR NEW.contact_id IS DISTINCT FROM OLD.contact_id OR
       NEW.issue_date IS DISTINCT FROM OLD.issue_date OR NEW.currency IS DISTINCT FROM OLD.currency OR
       NEW.fx_rate IS DISTINCT FROM OLD.fx_rate OR NEW.subtotal_minor IS DISTINCT FROM OLD.subtotal_minor OR
       NEW.tax_minor IS DISTINCT FROM OLD.tax_minor OR NEW.total_minor IS DISTINCT FROM OLD.total_minor OR
       NEW.entry_id IS DISTINCT FROM OLD.entry_id OR NEW.order_id IS DISTINCT FROM OLD.order_id) THEN
    RAISE EXCEPTION USING ERRCODE = 'BK005', MESSAGE = format('invoice %s is %s and frozen', OLD.number, OLD.state);
  END IF;
  IF OLD.state = 'cancelled' AND NEW.state <> 'cancelled' THEN
    RAISE EXCEPTION USING ERRCODE = 'BK005', MESSAGE = format('invoice %s is cancelled', coalesce(OLD.number, OLD.id::text));
  END IF;
  RETURN NEW;
END
$$;
CREATE TRIGGER invoices_guard BEFORE UPDATE OR DELETE ON books.invoices
  FOR EACH ROW EXECUTE FUNCTION books.invoice_guard();

-- ---------------------------------------------------------------------------------------------------------
CREATE TABLE books.payments (
  id                     uuid PRIMARY KEY,
  tenant_id              uuid NOT NULL REFERENCES platform.tenants(id),
  company_id             uuid NOT NULL,
  number                 text NOT NULL, -- = number of its journal entry (e.g. WAL/2026/000012)
  direction              text NOT NULL CHECK (direction IN ('inbound','outbound')),
  method                 text NOT NULL CHECK (method IN ('cash','bank','bkash','nagad','cod_courier','card')),
  journal_id             uuid NOT NULL,
  account_id             uuid NOT NULL, -- money / clearing account (Dr inbound, Cr outbound)
  counterpart_account_id uuid NOT NULL, -- AR, customer advances, AP …
  amount_minor           bigint NOT NULL CHECK (amount_minor > 0),
  currency               char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  fx_rate                numeric(18,8) NOT NULL DEFAULT 1 CHECK (fx_rate > 0),
  payment_date           date NOT NULL,
  contact_id             uuid,
  partner_name           text NOT NULL DEFAULT '' CHECK (length(partner_name) <= 200),
  order_id               uuid,
  ref                    text NOT NULL DEFAULT '' CHECK (length(ref) <= 200), -- wallet trx id, bank ref, courier settlement id
  memo                   text NOT NULL DEFAULT '' CHECK (length(memo) <= 1000),
  state                  text NOT NULL DEFAULT 'posted' CHECK (state IN ('posted','cancelled')),
  entry_id               uuid NOT NULL,
  amount_allocated_minor bigint NOT NULL DEFAULT 0 CHECK (amount_allocated_minor >= 0),
  amount_refunded_minor  bigint NOT NULL DEFAULT 0 CHECK (amount_refunded_minor >= 0),
  amount_forfeited_minor bigint NOT NULL DEFAULT 0 CHECK (amount_forfeited_minor >= 0),
  source_module          text NOT NULL DEFAULT 'books',
  source_ref             text,
  refund_of              uuid, -- outbound refund of an inbound payment (advance refunds)
  created_by             text NOT NULL DEFAULT '',
  created_at             timestamptz NOT NULL,
  updated_at             timestamptz NOT NULL,
  CONSTRAINT payments_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT payments_number_uq UNIQUE (tenant_id, company_id, number),
  CONSTRAINT payments_source_uq UNIQUE (tenant_id, source_module, source_ref),
  CONSTRAINT payments_company_fk FOREIGN KEY (tenant_id, company_id) REFERENCES books.companies (tenant_id, id),
  CONSTRAINT payments_journal_fk FOREIGN KEY (tenant_id, journal_id) REFERENCES books.journals (tenant_id, id),
  CONSTRAINT payments_account_fk FOREIGN KEY (tenant_id, account_id) REFERENCES books.accounts (tenant_id, id),
  CONSTRAINT payments_counterpart_fk FOREIGN KEY (tenant_id, counterpart_account_id) REFERENCES books.accounts (tenant_id, id),
  CONSTRAINT payments_entry_fk FOREIGN KEY (tenant_id, entry_id) REFERENCES books.journal_entries (tenant_id, id),
  CONSTRAINT payments_refund_of_fk FOREIGN KEY (tenant_id, refund_of) REFERENCES books.payments (tenant_id, id),
  CONSTRAINT payments_applied_le_amount
    CHECK (amount_allocated_minor + amount_refunded_minor + amount_forfeited_minor <= amount_minor)
);
-- A wallet trx id / bank reference is unique per tenant and method for money received (data-model §4.2).
CREATE UNIQUE INDEX payments_external_ref_uq ON books.payments (tenant_id, method, ref)
  WHERE ref <> '' AND direction = 'inbound' AND state = 'posted';
CREATE INDEX payments_list_idx ON books.payments (tenant_id, company_id, payment_date DESC, id DESC);
CREATE INDEX payments_order_idx ON books.payments (tenant_id, order_id) WHERE order_id IS NOT NULL;
SELECT platform.enable_tenant_rls('books.payments');

-- Settlement of an invoice by a payment or by a credit note. Soft-reversible (reversed_at) because an
-- applied customer advance is un-applied when the order is refused (D-051).
CREATE TABLE books.payment_allocations (
  id                uuid PRIMARY KEY,
  tenant_id         uuid NOT NULL REFERENCES platform.tenants(id),
  invoice_id        uuid NOT NULL,
  payment_id        uuid,
  credit_note_id    uuid,
  amount_minor      bigint NOT NULL CHECK (amount_minor > 0),
  entry_id          uuid, -- transfer entry (e.g. Dr customer advances / Cr AR) when the counterparts differ
  allocated_at      timestamptz NOT NULL,
  reversed_at       timestamptz,
  reversal_entry_id uuid,
  created_at        timestamptz NOT NULL,
  CONSTRAINT payment_allocations_one_source CHECK ((payment_id IS NULL) <> (credit_note_id IS NULL)),
  CONSTRAINT payment_allocations_invoice_fk FOREIGN KEY (tenant_id, invoice_id) REFERENCES books.invoices (tenant_id, id),
  CONSTRAINT payment_allocations_payment_fk FOREIGN KEY (tenant_id, payment_id) REFERENCES books.payments (tenant_id, id),
  CONSTRAINT payment_allocations_credit_fk FOREIGN KEY (tenant_id, credit_note_id) REFERENCES books.invoices (tenant_id, id),
  CONSTRAINT payment_allocations_entry_fk FOREIGN KEY (tenant_id, entry_id) REFERENCES books.journal_entries (tenant_id, id),
  CONSTRAINT payment_allocations_rev_entry_fk FOREIGN KEY (tenant_id, reversal_entry_id) REFERENCES books.journal_entries (tenant_id, id)
);
CREATE INDEX payment_allocations_invoice_idx ON books.payment_allocations (tenant_id, invoice_id);
CREATE INDEX payment_allocations_payment_idx ON books.payment_allocations (tenant_id, payment_id) WHERE payment_id IS NOT NULL;
CREATE INDEX payment_allocations_credit_idx ON books.payment_allocations (tenant_id, credit_note_id) WHERE credit_note_id IS NOT NULL;
SELECT platform.enable_tenant_rls('books.payment_allocations');

-- ---------------------------------------------------------------------------------------------------------
CREATE TABLE books.bank_statements (
  id                     uuid PRIMARY KEY,
  tenant_id              uuid NOT NULL REFERENCES platform.tenants(id),
  company_id             uuid NOT NULL,
  journal_id             uuid NOT NULL,
  account_id             uuid NOT NULL, -- the bank/wallet account reconciled
  name                   text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  statement_date         date NOT NULL,
  currency               char(3) NOT NULL,
  starting_balance_minor bigint NOT NULL DEFAULT 0,
  ending_balance_minor   bigint NOT NULL DEFAULT 0,
  line_count             int NOT NULL DEFAULT 0,
  source                 text NOT NULL DEFAULT 'import',
  imported_by            text NOT NULL DEFAULT '',
  created_at             timestamptz NOT NULL,
  updated_at             timestamptz NOT NULL,
  CONSTRAINT bank_statements_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT bank_statements_name_uq UNIQUE (tenant_id, company_id, account_id, name),
  CONSTRAINT bank_statements_company_fk FOREIGN KEY (tenant_id, company_id) REFERENCES books.companies (tenant_id, id),
  CONSTRAINT bank_statements_journal_fk FOREIGN KEY (tenant_id, journal_id) REFERENCES books.journals (tenant_id, id),
  CONSTRAINT bank_statements_account_fk FOREIGN KEY (tenant_id, account_id) REFERENCES books.accounts (tenant_id, id)
);
CREATE INDEX bank_statements_list_idx ON books.bank_statements (tenant_id, company_id, statement_date DESC, id DESC);
SELECT platform.enable_tenant_rls('books.bank_statements');

CREATE TABLE books.bank_statement_lines (
  id                   uuid PRIMARY KEY,
  tenant_id            uuid NOT NULL REFERENCES platform.tenants(id),
  statement_id         uuid NOT NULL,
  account_id           uuid NOT NULL, -- copied from the statement (unique external ids per account)
  line_no              int NOT NULL CHECK (line_no >= 1),
  txn_date             date NOT NULL,
  amount_minor         bigint NOT NULL CHECK (amount_minor <> 0), -- + money in, − money out
  ref                  text NOT NULL DEFAULT '' CHECK (length(ref) <= 200),
  description          text NOT NULL DEFAULT '' CHECK (length(description) <= 500),
  partner_name         text NOT NULL DEFAULT '' CHECK (length(partner_name) <= 200),
  external_id          text NOT NULL DEFAULT '' CHECK (length(external_id) <= 120),
  state                text NOT NULL DEFAULT 'unmatched' CHECK (state IN ('unmatched','reconciled','ignored')),
  journal_line_id      uuid, -- the ledger line on account_id this statement line reconciles
  counterpart_entry_id uuid, -- entry created from the statement line (bank fee, unknown deposit …)
  reconciled_at        timestamptz,
  reconciled_by        text NOT NULL DEFAULT '',
  created_at           timestamptz NOT NULL,
  updated_at           timestamptz NOT NULL,
  CONSTRAINT bank_statement_lines_no_uq UNIQUE (tenant_id, statement_id, line_no),
  CONSTRAINT bank_statement_lines_statement_fk FOREIGN KEY (tenant_id, statement_id) REFERENCES books.bank_statements (tenant_id, id),
  CONSTRAINT bank_statement_lines_jl_fk FOREIGN KEY (tenant_id, journal_line_id) REFERENCES books.journal_lines (tenant_id, id),
  CONSTRAINT bank_statement_lines_entry_fk FOREIGN KEY (tenant_id, counterpart_entry_id) REFERENCES books.journal_entries (tenant_id, id),
  CONSTRAINT bank_statement_lines_reconciled CHECK ((state = 'reconciled') = (journal_line_id IS NOT NULL))
);
CREATE UNIQUE INDEX bank_statement_lines_jl_uq ON books.bank_statement_lines (tenant_id, journal_line_id) WHERE journal_line_id IS NOT NULL;
CREATE UNIQUE INDEX bank_statement_lines_ext_uq ON books.bank_statement_lines (tenant_id, account_id, external_id) WHERE external_id <> '';
CREATE INDEX bank_statement_lines_stmt_idx ON books.bank_statement_lines (tenant_id, statement_id, line_no);
SELECT platform.enable_tenant_rls('books.bank_statement_lines');

-- ---------------------------------------------------------------------------------------------------------
-- Order lifecycle facts books has processed. Event delivery is at-least-once and unordered (event catalog §2.10):
-- a refusal that arrives before the dispatch must stop the late dispatch from invoicing a refused order.
CREATE TABLE books.order_marks (
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id),
  order_id    uuid NOT NULL,
  status      text NOT NULL CHECK (status ~ '^[a-z_]{1,40}$'),
  event_id    uuid,
  occurred_at timestamptz NOT NULL,
  created_at  timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, order_id, status)
);
SELECT platform.enable_tenant_rls('books.order_marks');
