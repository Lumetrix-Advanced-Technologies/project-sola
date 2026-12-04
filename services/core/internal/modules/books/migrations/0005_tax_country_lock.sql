-- owletly books: country-locked tax (founders' request 2026-12-02; kb/legal/tax-per-market.md; taxpack). Forward-only.
--
-- A workspace's tax regime is chosen by its country alone. This migration:
--   1. snapshots the regime on every invoice (tax_regime, tax_country) before anything moves;
--   2. aligns books.companies.country with the workspace country (platform.tenants.country is the only selector);
--   3. gives every tax code a country: a code of a built-in regime keeps that regime's country (BD VAT codes are BD,
--      AU GST codes are AU), any other code takes its workspace's country. BD VAT codes that were seeded into
--      non-Bangladeshi workspaces before the lock are therefore BD codes in a foreign company: they are archived and
--      can never be used again (posted history is untouched);
--   4. enforces the lock in the database: a tax code's country must equal its company's (SQLSTATE BK006 → 422
--      tax_country_locked), invoice and journal lines can only reference a tax of their company's country, and the
--      built-in regime codes can only carry their own country (CHECK taxes_regime_code_country);
--   5. adds the company's tax registration (legal name, BIN/ABN, status, address) and the invoice's buyer tax id.
-- The regime code lists below must match internal/platform/taxpack (TestMigrationCodeListsMatchTaxpack).

SET LOCAL app.bypass_rls = 'on'; -- backfills touch every tenant (RLS is forced, also for the table owner)

-- 1. invoice snapshot: the regime the document was issued under (C-LOCK-3) ---------------------------------------
ALTER TABLE books.invoices
  ADD COLUMN tax_regime   text NOT NULL DEFAULT '' CHECK (tax_regime ~ '^[A-Z_]{0,20}$'),
  ADD COLUMN tax_country  char(2) CHECK (tax_country IS NULL OR tax_country ~ '^[A-Z]{2}$'),
  ADD COLUMN buyer_tax_id text NOT NULL DEFAULT '' CHECK (length(buyer_tax_id) <= 40);
UPDATE books.invoices i
   SET tax_country = c.country,
       tax_regime  = CASE c.country WHEN 'BD' THEN 'BD_VAT' WHEN 'AU' THEN 'AU_GST' ELSE 'UNCONFIGURED' END
  FROM books.companies c
 WHERE c.id = i.company_id;
COMMENT ON COLUMN books.invoices.tax_regime IS 'taxpack regime the document was issued under (BD_VAT, AU_GST, UNCONFIGURED); frozen once posted';

-- 2. the company's country follows the workspace country (C-LOCK-1) --------------------------------------------
UPDATE books.companies c
   SET country = t.country, updated_at = now()
  FROM platform.tenants t
 WHERE t.id = c.tenant_id AND c.country IS DISTINCT FROM t.country;
ALTER TABLE books.companies
  ADD CONSTRAINT companies_country_format CHECK (country ~ '^[A-Z]{2}$'),
  ADD COLUMN legal_name text NOT NULL DEFAULT '' CHECK (length(legal_name) <= 200),
  ADD COLUMN tax_id     text NOT NULL DEFAULT '' CHECK (length(tax_id) <= 40),            -- BIN / ABN / tax id
  ADD COLUMN tax_status text NOT NULL DEFAULT '' CHECK (tax_status ~ '^[a-z_]{0,40}$'),  -- '' = undeclared
  ADD COLUMN address    text NOT NULL DEFAULT '' CHECK (length(address) <= 500);
COMMENT ON COLUMN books.companies.tax_status IS 'merchant-declared registration status of the country regime (taxpack); empty = undeclared';

-- 3. tax codes carry their country ---------------------------------------------------------------------------------
ALTER TABLE books.taxes ADD COLUMN country char(2);
UPDATE books.taxes x
   SET country = CASE
         WHEN x.code IN ('VAT15','VAT7_5','VAT5','VAT0','VATEX','VAT15P','VAT7_5P','VAT5P','VATEXP') THEN 'BD'
         WHEN x.code IN ('GST10','GST_FREE','GST_EXPORT','INPUT_TAXED','GST10P','GST10_CAP','GST_FREE_P','INPUT_TAXED_P','GST10_RC') THEN 'AU'
         ELSE c.country END
  FROM books.companies c
 WHERE c.id = x.company_id;
UPDATE books.taxes x
   SET archived_at = coalesce(x.archived_at, now()), updated_at = now()
  FROM books.companies c
 WHERE c.id = x.company_id AND x.country <> c.country;
ALTER TABLE books.taxes
  ALTER COLUMN country SET NOT NULL,
  ADD CONSTRAINT taxes_country_format CHECK (country ~ '^[A-Z]{2}$'),
  ADD CONSTRAINT taxes_regime_code_country CHECK (
    (code NOT IN ('VAT15','VAT7_5','VAT5','VAT0','VATEX','VAT15P','VAT7_5P','VAT5P','VATEXP') OR country = 'BD') AND
    (code NOT IN ('GST10','GST_FREE','GST_EXPORT','INPUT_TAXED','GST10P','GST10_CAP','GST_FREE_P','INPUT_TAXED_P','GST10_RC') OR country = 'AU'));
COMMENT ON COLUMN books.taxes.country IS 'ISO country of the tax regime this code belongs to; must equal the company country (BK006)';

-- 4. the lock, in the database --------------------------------------------------------------------------------------
CREATE OR REPLACE FUNCTION books.tax_country_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
  v_country text;
BEGIN
  SELECT country INTO v_country FROM books.companies WHERE id = NEW.company_id;
  IF NEW.country IS DISTINCT FROM v_country THEN
    RAISE EXCEPTION USING ERRCODE = 'BK006',
      MESSAGE = format('tax %s is a %s tax; this company is in %s and can only use its own country''s tax codes',
                       NEW.code, NEW.country, coalesce(v_country, '?'));
  END IF;
  RETURN NEW;
END
$$;
CREATE TRIGGER taxes_country_guard BEFORE INSERT OR UPDATE ON books.taxes
  FOR EACH ROW EXECUTE FUNCTION books.tax_country_guard();

-- Lines may only reference a tax whose country is its company's country (a code left behind by a country change, or
-- one of the archived foreign codes of step 3, can never be used again). A reversal entry mirrors history and may
-- carry the original's (now locked) code: it removes that tax, it never charges it.
CREATE OR REPLACE FUNCTION books.tax_use_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
  v_tax     text;
  v_company text;
  v_code    text;
BEGIN
  IF NEW.tax_id IS NULL THEN
    RETURN NEW;
  END IF;
  IF TG_TABLE_NAME = 'journal_lines' THEN -- nested: NEW.entry_id only exists on journal lines
    IF EXISTS (SELECT 1 FROM books.journal_entries WHERE id = NEW.entry_id AND reversal_of IS NOT NULL) THEN
      RETURN NEW;
    END IF;
  END IF;
  SELECT t.country, c.country, t.code INTO v_tax, v_company, v_code
    FROM books.taxes t JOIN books.companies c ON c.id = t.company_id
   WHERE t.id = NEW.tax_id;
  IF v_tax IS DISTINCT FROM v_company THEN
    RAISE EXCEPTION USING ERRCODE = 'BK006',
      MESSAGE = format('tax %s is a %s tax; this company is in %s and can only use its own country''s tax codes',
                       coalesce(v_code, NEW.tax_id::text), coalesce(v_tax, '?'), coalesce(v_company, '?'));
  END IF;
  RETURN NEW;
END
$$;
CREATE TRIGGER invoice_lines_tax_country BEFORE INSERT OR UPDATE OF tax_id ON books.invoice_lines
  FOR EACH ROW EXECUTE FUNCTION books.tax_use_guard();
CREATE TRIGGER journal_lines_tax_country BEFORE INSERT ON books.journal_lines
  FOR EACH ROW EXECUTE FUNCTION books.tax_use_guard();

-- 5. posted documents keep their tax snapshot and buyer tax id (extends 0004's guard) --------------------------------
CREATE OR REPLACE FUNCTION books.invoice_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' THEN
    IF OLD.state <> 'draft' THEN
      RAISE EXCEPTION USING ERRCODE = 'BK005', MESSAGE = format('invoice %s is %s and cannot be deleted', OLD.number, OLD.state);
    END IF;
    RETURN OLD;
  END IF;
  IF OLD.state <> 'draft' AND NEW.state = 'draft' THEN
    RAISE EXCEPTION USING ERRCODE = 'BK005',
      MESSAGE = format('invoice %s is %s and cannot return to draft', coalesce(OLD.number, OLD.id::text), OLD.state);
  END IF;
  IF OLD.state <> 'draft' AND (
       NEW.kind IS DISTINCT FROM OLD.kind OR NEW.number IS DISTINCT FROM OLD.number OR
       NEW.company_id IS DISTINCT FROM OLD.company_id OR NEW.contact_id IS DISTINCT FROM OLD.contact_id OR
       NEW.supplier_id IS DISTINCT FROM OLD.supplier_id OR NEW.origin_invoice_id IS DISTINCT FROM OLD.origin_invoice_id OR
       NEW.receivable_account_id IS DISTINCT FROM OLD.receivable_account_id OR NEW.tax_inclusive IS DISTINCT FROM OLD.tax_inclusive OR
       NEW.issue_date IS DISTINCT FROM OLD.issue_date OR NEW.currency IS DISTINCT FROM OLD.currency OR
       NEW.fx_rate IS DISTINCT FROM OLD.fx_rate OR NEW.subtotal_minor IS DISTINCT FROM OLD.subtotal_minor OR
       NEW.tax_minor IS DISTINCT FROM OLD.tax_minor OR NEW.total_minor IS DISTINCT FROM OLD.total_minor OR
       NEW.entry_id IS DISTINCT FROM OLD.entry_id OR NEW.order_id IS DISTINCT FROM OLD.order_id OR
       NEW.tax_regime IS DISTINCT FROM OLD.tax_regime OR NEW.tax_country IS DISTINCT FROM OLD.tax_country OR
       NEW.buyer_tax_id IS DISTINCT FROM OLD.buyer_tax_id) THEN
    RAISE EXCEPTION USING ERRCODE = 'BK005', MESSAGE = format('invoice %s is %s and frozen', OLD.number, OLD.state);
  END IF;
  IF OLD.state = 'cancelled' AND NEW.state <> 'cancelled' THEN
    RAISE EXCEPTION USING ERRCODE = 'BK005', MESSAGE = format('invoice %s is cancelled', coalesce(OLD.number, OLD.id::text));
  END IF;
  RETURN NEW;
END
$$;
