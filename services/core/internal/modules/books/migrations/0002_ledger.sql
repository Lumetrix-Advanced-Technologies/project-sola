-- owletly books: ledger core (ADR-0008, D-009). Forward-only.
--
-- Invariants enforced IN THE DATABASE (not only in Go):
--   * every journal entry balances (Σ debit_minor = Σ credit_minor, base currency, ≥ 2 lines) — checked at
--     COMMIT by DEFERRABLE INITIALLY DEFERRED constraint triggers (SQLSTATE BK001);
--   * posted entries and their lines are immutable: lines can never be updated/deleted, entries can only flip
--     posted → reversed through books.mark_entry_reversed() (SQLSTATE BK002);
--   * nothing can be posted into a locked fiscal period or on/before the company's hard lock date (BK003);
--   * lines only hit active accounts of the entry's own company (BK004);
--   * posted invoices are frozen (BK005).
-- Custom SQLSTATEs are mapped to problem+json codes by store.go (mapPgErr).

-- ---------------------------------------------------------------------------------------------------------
-- Companies: the books-side configuration of a legal entity. v0.1 has one default company per tenant
-- (identity.companies is 1:1 with the tenant); company_id is carried everywhere so multi-company is additive.
CREATE TABLE books.companies (
  id                      uuid PRIMARY KEY,
  tenant_id               uuid NOT NULL REFERENCES platform.tenants(id),
  name                    text NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
  country                 char(2) NOT NULL DEFAULT 'BD',
  base_currency           char(3) NOT NULL DEFAULT 'BDT' CHECK (base_currency ~ '^[A-Z]{3}$'),
  fiscal_year_start_month int  NOT NULL DEFAULT 7 CHECK (fiscal_year_start_month BETWEEN 1 AND 12),
  lock_date               date, -- hard lock: no entry dated on/before this day (books.lock_period)
  is_default              boolean NOT NULL DEFAULT false,
  created_at              timestamptz NOT NULL,
  updated_at              timestamptz NOT NULL,
  CONSTRAINT companies_tenant_id_uq UNIQUE (tenant_id, id)
);
CREATE UNIQUE INDEX companies_default_uq ON books.companies (tenant_id) WHERE is_default;
SELECT platform.enable_tenant_rls('books.companies');
COMMENT ON TABLE books.companies IS 'Books configuration per legal entity: base currency, fiscal year, hard lock date.';

-- ---------------------------------------------------------------------------------------------------------
CREATE TABLE books.accounts (
  id           uuid PRIMARY KEY,
  tenant_id    uuid NOT NULL REFERENCES platform.tenants(id),
  company_id   uuid NOT NULL,
  code         text NOT NULL CHECK (code ~ '^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$'),
  name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
  name_bn      text NOT NULL DEFAULT '' CHECK (length(name_bn) <= 200),
  type         text NOT NULL CHECK (type IN ('asset','liability','equity','income','expense')),
  subtype      text NOT NULL DEFAULT 'other' CHECK (subtype ~ '^[a-z][a-z0-9_]{0,39}$'),
  parent_id    uuid,
  reconcilable boolean NOT NULL DEFAULT false,
  currency     char(3) CHECK (currency IS NULL OR currency ~ '^[A-Z]{3}$'), -- NULL = base currency
  description  text NOT NULL DEFAULT '' CHECK (length(description) <= 1000),
  is_system    boolean NOT NULL DEFAULT false, -- used by automation (settings.accounts); cannot be archived
  archived_at  timestamptz,
  created_at   timestamptz NOT NULL,
  updated_at   timestamptz NOT NULL,
  CONSTRAINT accounts_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT accounts_code_uq UNIQUE (tenant_id, company_id, code),
  CONSTRAINT accounts_company_fk FOREIGN KEY (tenant_id, company_id) REFERENCES books.companies (tenant_id, id),
  CONSTRAINT accounts_parent_fk FOREIGN KEY (tenant_id, parent_id) REFERENCES books.accounts (tenant_id, id),
  CONSTRAINT accounts_parent_not_self CHECK (parent_id IS NULL OR parent_id <> id)
);
CREATE INDEX accounts_company_type_idx ON books.accounts (tenant_id, company_id, type, code);
SELECT platform.enable_tenant_rls('books.accounts');

-- ---------------------------------------------------------------------------------------------------------
CREATE TABLE books.journals (
  id                 uuid PRIMARY KEY,
  tenant_id          uuid NOT NULL REFERENCES platform.tenants(id),
  company_id         uuid NOT NULL,
  code               text NOT NULL CHECK (code ~ '^[A-Z][A-Z0-9]{1,9}$'),
  name               text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
  type               text NOT NULL CHECK (type IN ('sale','purchase','bank','cash','wallet','cod','general')),
  default_account_id uuid, -- the money account of bank/cash/wallet/cod journals
  archived_at        timestamptz,
  created_at         timestamptz NOT NULL,
  updated_at         timestamptz NOT NULL,
  CONSTRAINT journals_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT journals_code_uq UNIQUE (tenant_id, company_id, code),
  CONSTRAINT journals_company_fk FOREIGN KEY (tenant_id, company_id) REFERENCES books.companies (tenant_id, id),
  CONSTRAINT journals_account_fk FOREIGN KEY (tenant_id, default_account_id) REFERENCES books.accounts (tenant_id, id)
);
SELECT platform.enable_tenant_rls('books.journals');

-- Gapless per-series counters (journal codes, invoice prefixes) per fiscal year (data-model C12).
-- Allocated with SELECT … FOR UPDATE inside the posting transaction, so a rollback returns the number.
CREATE TABLE books.sequences (
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id),
  company_id  uuid NOT NULL,
  series      text NOT NULL CHECK (series ~ '^[A-Z][A-Z0-9]{0,9}$'),
  fiscal_year int  NOT NULL CHECK (fiscal_year BETWEEN 1900 AND 9999),
  next_value  bigint NOT NULL DEFAULT 1 CHECK (next_value >= 1),
  updated_at  timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, company_id, series, fiscal_year)
);
SELECT platform.enable_tenant_rls('books.sequences');

-- ---------------------------------------------------------------------------------------------------------
CREATE TABLE books.taxes (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id),
  company_id  uuid NOT NULL,
  code        text NOT NULL CHECK (code ~ '^[A-Z][A-Z0-9_]{1,19}$'),
  name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
  name_bn     text NOT NULL DEFAULT '',
  rate_bps    int  NOT NULL CHECK (rate_bps BETWEEN 0 AND 10000), -- 1500 = 15 %
  scope       text NOT NULL CHECK (scope IN ('sales','purchase')),
  inclusive   boolean NOT NULL DEFAULT false,
  account_id  uuid, -- VAT output (sales) / VAT input (purchase); NULL only for 0 % / exempt
  mushak_code text NOT NULL DEFAULT '' CHECK (length(mushak_code) <= 40), -- Mushak-9.1 return note
  archived_at timestamptz,
  created_at  timestamptz NOT NULL,
  updated_at  timestamptz NOT NULL,
  CONSTRAINT taxes_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT taxes_code_uq UNIQUE (tenant_id, company_id, code),
  CONSTRAINT taxes_company_fk FOREIGN KEY (tenant_id, company_id) REFERENCES books.companies (tenant_id, id),
  CONSTRAINT taxes_account_fk FOREIGN KEY (tenant_id, account_id) REFERENCES books.accounts (tenant_id, id),
  CONSTRAINT taxes_account_required CHECK (rate_bps = 0 OR account_id IS NOT NULL)
);
SELECT platform.enable_tenant_rls('books.taxes');

-- ---------------------------------------------------------------------------------------------------------
CREATE TABLE books.fiscal_periods (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id),
  company_id  uuid NOT NULL,
  fiscal_year int  NOT NULL, -- start year of the fiscal year (BD FY 2026-27 → 2026)
  name        text NOT NULL, -- "2026-11"
  starts_on   date NOT NULL,
  ends_on     date NOT NULL,
  locked_at   timestamptz,
  locked_by   text NOT NULL DEFAULT '',
  created_at  timestamptz NOT NULL,
  updated_at  timestamptz NOT NULL,
  CONSTRAINT fiscal_periods_range CHECK (ends_on >= starts_on),
  CONSTRAINT fiscal_periods_start_uq UNIQUE (tenant_id, company_id, starts_on),
  CONSTRAINT fiscal_periods_company_fk FOREIGN KEY (tenant_id, company_id) REFERENCES books.companies (tenant_id, id)
);
CREATE INDEX fiscal_periods_locked_idx ON books.fiscal_periods (tenant_id, company_id, ends_on) WHERE locked_at IS NOT NULL;
SELECT platform.enable_tenant_rls('books.fiscal_periods');

CREATE TABLE books.fx_rates (
  id            uuid PRIMARY KEY,
  tenant_id     uuid NOT NULL REFERENCES platform.tenants(id),
  rate_date     date NOT NULL,
  from_currency char(3) NOT NULL CHECK (from_currency ~ '^[A-Z]{3}$'),
  to_currency   char(3) NOT NULL CHECK (to_currency ~ '^[A-Z]{3}$'),
  rate          numeric(18,8) NOT NULL CHECK (rate > 0), -- 1 from = rate to
  source        text NOT NULL DEFAULT 'manual',
  created_by    text NOT NULL DEFAULT '',
  created_at    timestamptz NOT NULL,
  CONSTRAINT fx_rates_pair_differs CHECK (from_currency <> to_currency),
  CONSTRAINT fx_rates_uq UNIQUE (tenant_id, from_currency, to_currency, rate_date)
);
SELECT platform.enable_tenant_rls('books.fx_rates');

-- ---------------------------------------------------------------------------------------------------------
CREATE TABLE books.journal_entries (
  id            uuid PRIMARY KEY,
  tenant_id     uuid NOT NULL REFERENCES platform.tenants(id),
  company_id    uuid NOT NULL,
  journal_id    uuid NOT NULL,
  number        text NOT NULL, -- SAL/2026/000123 (gapless per journal and fiscal year)
  entry_date    date NOT NULL,
  ref           text NOT NULL DEFAULT '' CHECK (length(ref) <= 200),
  memo          text NOT NULL DEFAULT '' CHECK (length(memo) <= 2000),
  source_module text NOT NULL DEFAULT 'books' CHECK (source_module ~ '^[a-z][a-z0-9_]{0,30}$'),
  source_type   text NOT NULL DEFAULT 'manual' CHECK (length(source_type) BETWEEN 1 AND 40),
  source_id     uuid,
  source_ref    text CHECK (source_ref IS NULL OR length(source_ref) BETWEEN 1 AND 200), -- idempotency key
  state         text NOT NULL DEFAULT 'posted' CHECK (state IN ('posted','reversed')),
  reversal_of   uuid,
  reversed_by   uuid,
  reversed_at   timestamptz,
  currency      char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'), -- transaction currency
  fx_rate       numeric(18,8) NOT NULL DEFAULT 1 CHECK (fx_rate > 0), -- 1 currency = fx_rate base
  total_minor   bigint NOT NULL CHECK (total_minor > 0), -- Σ debit_minor (base); verified at commit
  created_by    text NOT NULL DEFAULT '',
  posted_at     timestamptz NOT NULL,
  created_at    timestamptz NOT NULL,
  CONSTRAINT journal_entries_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT journal_entries_number_uq UNIQUE (tenant_id, company_id, number),
  CONSTRAINT journal_entries_source_uq UNIQUE (tenant_id, source_module, source_ref),
  CONSTRAINT journal_entries_one_reversal_uq UNIQUE (tenant_id, reversal_of),
  CONSTRAINT journal_entries_company_fk FOREIGN KEY (tenant_id, company_id) REFERENCES books.companies (tenant_id, id),
  CONSTRAINT journal_entries_journal_fk FOREIGN KEY (tenant_id, journal_id) REFERENCES books.journals (tenant_id, id),
  CONSTRAINT journal_entries_reversal_fk FOREIGN KEY (tenant_id, reversal_of) REFERENCES books.journal_entries (tenant_id, id),
  CONSTRAINT journal_entries_reversed_by_fk FOREIGN KEY (tenant_id, reversed_by) REFERENCES books.journal_entries (tenant_id, id)
    DEFERRABLE INITIALLY DEFERRED,
  CONSTRAINT journal_entries_not_self_reversal CHECK (reversal_of IS NULL OR reversal_of <> id),
  CONSTRAINT journal_entries_reversed_consistent CHECK ((state = 'reversed') = (reversed_by IS NOT NULL))
);
CREATE INDEX journal_entries_date_idx ON books.journal_entries (tenant_id, company_id, entry_date DESC, id DESC);
CREATE INDEX journal_entries_journal_idx ON books.journal_entries (tenant_id, journal_id, entry_date DESC);
CREATE INDEX journal_entries_source_id_idx ON books.journal_entries (tenant_id, source_type, source_id) WHERE source_id IS NOT NULL;
SELECT platform.enable_tenant_rls('books.journal_entries');

CREATE TABLE books.journal_lines (
  id                    uuid PRIMARY KEY,
  tenant_id             uuid NOT NULL REFERENCES platform.tenants(id),
  entry_id              uuid NOT NULL,
  line_no               int  NOT NULL CHECK (line_no >= 1),
  company_id            uuid NOT NULL, -- denormalised from the entry by trigger (reports index)
  entry_date            date NOT NULL, -- denormalised from the entry by trigger
  account_id            uuid NOT NULL,
  contact_id            uuid, -- crm contact or stock supplier (no FK across schemas, D-048)
  partner_name          text NOT NULL DEFAULT '' CHECK (length(partner_name) <= 200),
  debit_minor           bigint NOT NULL DEFAULT 0 CHECK (debit_minor >= 0),
  credit_minor          bigint NOT NULL DEFAULT 0 CHECK (credit_minor >= 0),
  currency              char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  amount_currency_minor bigint NOT NULL, -- signed amount in `currency` (+ debit, − credit)
  tax_id                uuid,
  tax_role              text CHECK (tax_role IS NULL OR tax_role IN ('base','tax')),
  description           text NOT NULL DEFAULT '' CHECK (length(description) <= 500),
  created_at            timestamptz NOT NULL,
  CONSTRAINT journal_lines_one_side CHECK ((debit_minor = 0) <> (credit_minor = 0)),
  CONSTRAINT journal_lines_tax_role CHECK ((tax_id IS NULL) = (tax_role IS NULL)),
  CONSTRAINT journal_lines_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT journal_lines_line_no_uq UNIQUE (tenant_id, entry_id, line_no),
  CONSTRAINT journal_lines_entry_fk FOREIGN KEY (tenant_id, entry_id) REFERENCES books.journal_entries (tenant_id, id),
  CONSTRAINT journal_lines_account_fk FOREIGN KEY (tenant_id, account_id) REFERENCES books.accounts (tenant_id, id),
  CONSTRAINT journal_lines_tax_fk FOREIGN KEY (tenant_id, tax_id) REFERENCES books.taxes (tenant_id, id)
);
CREATE INDEX journal_lines_entry_idx ON books.journal_lines (tenant_id, entry_id);
CREATE INDEX journal_lines_account_date_idx ON books.journal_lines (tenant_id, company_id, account_id, entry_date, id);
CREATE INDEX journal_lines_contact_idx ON books.journal_lines (tenant_id, contact_id, entry_date) WHERE contact_id IS NOT NULL;
CREATE INDEX journal_lines_tax_idx ON books.journal_lines (tenant_id, company_id, tax_id, entry_date) WHERE tax_id IS NOT NULL;
SELECT platform.enable_tenant_rls('books.journal_lines');

-- Report cache: daily debit/credit per account, maintained in the posting transaction (store.go) and
-- rebuildable from journal_lines (books.rebuild_report_cache). Derived data — never the source of truth.
CREATE TABLE books.account_balances (
  tenant_id    uuid NOT NULL REFERENCES platform.tenants(id),
  company_id   uuid NOT NULL,
  account_id   uuid NOT NULL,
  balance_date date NOT NULL,
  debit_minor  bigint NOT NULL DEFAULT 0 CHECK (debit_minor >= 0),
  credit_minor bigint NOT NULL DEFAULT 0 CHECK (credit_minor >= 0),
  PRIMARY KEY (tenant_id, company_id, account_id, balance_date)
);
CREATE INDEX account_balances_date_idx ON books.account_balances (tenant_id, company_id, balance_date);
SELECT platform.enable_tenant_rls('books.account_balances');

-- Failed posting requests (validation), for ops visibility; mirrors books.posting.rejected events.
CREATE TABLE books.posting_rejections (
  id            uuid PRIMARY KEY,
  tenant_id     uuid NOT NULL REFERENCES platform.tenants(id),
  source_module text NOT NULL,
  source_ref    text NOT NULL,
  reason        text NOT NULL CHECK (reason IN ('unbalanced','period_closed','account_missing','currency_mismatch','invalid')),
  detail        text NOT NULL DEFAULT '',
  created_at    timestamptz NOT NULL
);
CREATE INDEX posting_rejections_created_idx ON books.posting_rejections (tenant_id, created_at DESC);
SELECT platform.enable_tenant_rls('books.posting_rejections');

-- ---------------------------------------------------------------------------------------------------------
-- Triggers: denormalise + validate lines on insert.
CREATE OR REPLACE FUNCTION books.journal_line_before_insert() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
  e books.journal_entries%ROWTYPE;
  a books.accounts%ROWTYPE;
BEGIN
  SELECT * INTO e FROM books.journal_entries WHERE id = NEW.entry_id;
  IF NOT FOUND THEN
    RAISE EXCEPTION USING ERRCODE = 'BK004', MESSAGE = format('journal entry %s does not exist', NEW.entry_id);
  END IF;
  SELECT * INTO a FROM books.accounts WHERE id = NEW.account_id;
  IF NOT FOUND OR a.company_id <> e.company_id THEN
    RAISE EXCEPTION USING ERRCODE = 'BK004', MESSAGE = format('account %s does not belong to the entry''s company', NEW.account_id);
  END IF;
  IF a.archived_at IS NOT NULL THEN
    RAISE EXCEPTION USING ERRCODE = 'BK004', MESSAGE = format('account %s (%s) is archived', a.code, a.name);
  END IF;
  NEW.company_id := e.company_id;
  NEW.entry_date := e.entry_date;
  RETURN NEW;
END
$$;
CREATE TRIGGER journal_lines_before_insert BEFORE INSERT ON books.journal_lines
  FOR EACH ROW EXECUTE FUNCTION books.journal_line_before_insert();

-- Period lock on entry insert.
CREATE OR REPLACE FUNCTION books.journal_entry_before_insert() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
  v_lock date;
  v_period text;
BEGIN
  IF NEW.state <> 'posted' OR NEW.reversed_by IS NOT NULL THEN
    RAISE EXCEPTION USING ERRCODE = 'BK002', MESSAGE = 'journal entries are inserted as posted';
  END IF;
  SELECT lock_date INTO v_lock FROM books.companies WHERE id = NEW.company_id;
  IF v_lock IS NOT NULL AND NEW.entry_date <= v_lock THEN
    RAISE EXCEPTION USING ERRCODE = 'BK003',
      MESSAGE = format('cannot post on %s: books are locked through %s', NEW.entry_date, v_lock);
  END IF;
  SELECT name INTO v_period FROM books.fiscal_periods
   WHERE company_id = NEW.company_id AND locked_at IS NOT NULL
     AND NEW.entry_date BETWEEN starts_on AND ends_on
   LIMIT 1;
  IF FOUND THEN
    RAISE EXCEPTION USING ERRCODE = 'BK003',
      MESSAGE = format('cannot post on %s: fiscal period %s is locked', NEW.entry_date, v_period);
  END IF;
  RETURN NEW;
END
$$;
CREATE TRIGGER journal_entries_before_insert BEFORE INSERT ON books.journal_entries
  FOR EACH ROW EXECUTE FUNCTION books.journal_entry_before_insert();

-- Balance check (deferred to COMMIT so lines can be inserted one by one).
CREATE OR REPLACE FUNCTION books.assert_entry_balanced() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
  v_id     uuid;
  v_total  bigint;
  v_n      int;
  v_debit  bigint;
  v_credit bigint;
  v_ncur   int;
  v_amtcur bigint;
  v_number text;
BEGIN
  IF TG_TABLE_NAME = 'journal_lines' THEN
    v_id := NEW.entry_id;
  ELSE
    v_id := NEW.id;
  END IF;
  SELECT total_minor, number INTO v_total, v_number FROM books.journal_entries WHERE id = v_id;
  IF NOT FOUND THEN
    RETURN NULL;
  END IF;
  SELECT count(*), coalesce(sum(debit_minor), 0), coalesce(sum(credit_minor), 0),
         count(DISTINCT currency), coalesce(sum(amount_currency_minor), 0)
    INTO v_n, v_debit, v_credit, v_ncur, v_amtcur
    FROM books.journal_lines WHERE entry_id = v_id;
  IF v_n < 2 THEN
    RAISE EXCEPTION USING ERRCODE = 'BK001',
      MESSAGE = format('journal entry %s has %s line(s); at least two are required', v_number, v_n);
  END IF;
  IF v_debit <> v_credit THEN
    RAISE EXCEPTION USING ERRCODE = 'BK001',
      MESSAGE = format('journal entry %s is unbalanced: debits %s <> credits %s', v_number, v_debit, v_credit);
  END IF;
  IF v_debit <> v_total THEN
    RAISE EXCEPTION USING ERRCODE = 'BK001',
      MESSAGE = format('journal entry %s total %s does not match its lines (%s)', v_number, v_total, v_debit);
  END IF;
  IF v_ncur = 1 AND v_amtcur <> 0 THEN
    RAISE EXCEPTION USING ERRCODE = 'BK001',
      MESSAGE = format('journal entry %s is unbalanced in its transaction currency by %s', v_number, v_amtcur);
  END IF;
  RETURN NULL;
END
$$;
CREATE CONSTRAINT TRIGGER journal_lines_balanced AFTER INSERT ON books.journal_lines
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION books.assert_entry_balanced();
CREATE CONSTRAINT TRIGGER journal_entries_balanced AFTER INSERT ON books.journal_entries
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION books.assert_entry_balanced();

-- Immutability.
CREATE OR REPLACE FUNCTION books.journal_line_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION USING ERRCODE = 'BK002', MESSAGE = 'posted journal lines are immutable; post a reversal instead';
END
$$;
CREATE TRIGGER journal_lines_immutable BEFORE UPDATE OR DELETE ON books.journal_lines
  FOR EACH ROW EXECUTE FUNCTION books.journal_line_immutable();
CREATE TRIGGER journal_lines_no_truncate BEFORE TRUNCATE ON books.journal_lines
  FOR EACH STATEMENT EXECUTE FUNCTION books.journal_line_immutable();

CREATE OR REPLACE FUNCTION books.journal_entry_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
  o books.journal_entries%ROWTYPE;
  n books.journal_entries%ROWTYPE;
BEGIN
  IF TG_OP <> 'UPDATE' THEN
    RAISE EXCEPTION USING ERRCODE = 'BK002', MESSAGE = 'journal entries cannot be deleted; post a reversal instead';
  END IF;
  o := OLD; n := NEW;
  o.state := NULL; n.state := NULL;
  o.reversed_by := NULL; n.reversed_by := NULL;
  o.reversed_at := NULL; n.reversed_at := NULL;
  IF o IS DISTINCT FROM n OR OLD.state <> 'posted' OR NEW.state <> 'reversed' OR NEW.reversed_by IS NULL THEN
    RAISE EXCEPTION USING ERRCODE = 'BK002',
      MESSAGE = format('journal entry %s is immutable (only posted → reversed via books.mark_entry_reversed)', OLD.number);
  END IF;
  IF current_setting('books.reversal', true) IS DISTINCT FROM NEW.reversed_by::text THEN
    RAISE EXCEPTION USING ERRCODE = 'BK002', MESSAGE = 'entries are flipped to reversed only by books.mark_entry_reversed()';
  END IF;
  IF NOT EXISTS (SELECT 1 FROM books.journal_entries WHERE id = NEW.reversed_by AND reversal_of = OLD.id) THEN
    RAISE EXCEPTION USING ERRCODE = 'BK002', MESSAGE = format('entry %s is not a reversal of %s', NEW.reversed_by, OLD.number);
  END IF;
  RETURN NEW;
END
$$;
CREATE TRIGGER journal_entries_guard BEFORE UPDATE OR DELETE ON books.journal_entries
  FOR EACH ROW EXECUTE FUNCTION books.journal_entry_guard();
CREATE TRIGGER journal_entries_no_truncate BEFORE TRUNCATE ON books.journal_entries
  FOR EACH STATEMENT EXECUTE FUNCTION books.journal_line_immutable();

-- The only way to flip an entry to reversed (the mirror entry must already be inserted).
CREATE OR REPLACE FUNCTION books.mark_entry_reversed(p_entry uuid, p_reversal uuid, p_at timestamptz) RETURNS void
LANGUAGE plpgsql AS $$
BEGIN
  PERFORM set_config('books.reversal', p_reversal::text, true);
  UPDATE books.journal_entries SET state = 'reversed', reversed_by = p_reversal, reversed_at = p_at
   WHERE id = p_entry AND state = 'posted';
  IF NOT FOUND THEN
    PERFORM set_config('books.reversal', '', true);
    RAISE EXCEPTION USING ERRCODE = 'BK002', MESSAGE = format('entry %s is not posted (already reversed?)', p_entry);
  END IF;
  PERFORM set_config('books.reversal', '', true);
END
$$;
