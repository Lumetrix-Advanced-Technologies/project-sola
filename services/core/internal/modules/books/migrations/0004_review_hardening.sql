-- owletly books: independent-review hardening (2026-11-21). Forward-only.
--
-- 1. Period lock vs concurrent postings. The insert trigger read books.companies.lock_date with a plain SELECT, so a
--    posting that started before books.lock_period committed could still commit an entry dated inside the freshly
--    locked range (READ COMMITTED: the lock transaction's row lock does not block plain reads). The trigger now
--    takes FOR SHARE on the company row: it waits for an in-flight lock (which updates that row) and then sees the
--    new lock date; a lock in turn waits for in-flight postings (FOR SHARE conflicts with the lock's UPDATE).
CREATE OR REPLACE FUNCTION books.journal_entry_before_insert() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
  v_lock date;
  v_period text;
BEGIN
  IF NEW.state <> 'posted' OR NEW.reversed_by IS NOT NULL THEN
    RAISE EXCEPTION USING ERRCODE = 'BK002', MESSAGE = 'journal entries are inserted as posted';
  END IF;
  SELECT lock_date INTO v_lock FROM books.companies WHERE id = NEW.company_id FOR SHARE;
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

-- 2. Posted documents could be flipped back to draft by a plain UPDATE (the guard froze the money columns but not
--    the state), after which invoice_line_guard let their lines be rewritten under a posted journal entry. A
--    document that left draft never returns to it.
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
       NEW.entry_id IS DISTINCT FROM OLD.entry_id OR NEW.order_id IS DISTINCT FROM OLD.order_id) THEN
    RAISE EXCEPTION USING ERRCODE = 'BK005', MESSAGE = format('invoice %s is %s and frozen', OLD.number, OLD.state);
  END IF;
  IF OLD.state = 'cancelled' AND NEW.state <> 'cancelled' THEN
    RAISE EXCEPTION USING ERRCODE = 'BK005', MESSAGE = format('invoice %s is cancelled', coalesce(OLD.number, OLD.id::text));
  END IF;
  RETURN NEW;
END
$$;
