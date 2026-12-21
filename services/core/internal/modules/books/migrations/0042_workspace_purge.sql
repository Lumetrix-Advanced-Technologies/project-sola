-- books 0042 (2026-12-08): a deliberate purge of ONE whole workspace may delete that workspace's posted ledger and
-- issued invoices with everything else it holds (review 2026-12-08: `owletly alpha graduate --confirm` and
-- `owletly dev prune-e2e` stopped on BK002 for every workspace that had ever posted an entry — a TEST order, a
-- simulated payment, a billing invoice — so graduation could never complete).
--
-- Every guard below stays absolute for everything else. A DELETE passes it only when BOTH hold:
--   * the transaction set owletly.purge_tenant to exactly that row's workspace (devprune.DeleteWorkspace does, in the
--     one transaction that deletes every row of the workspace and then the workspace itself), and
--   * the statement runs as the role that owns the books tables: the migration owner (OWLETLY_MIGRATE_DATABASE_URL in
--     production, the compose superuser in dev). The runtime role owletly_app owns nothing (BUG-0015,
--     db.CheckRuntimeRole), so setting the setting from the runtime pool — or from an SQL injection there — changes
--     nothing: in a workspace that keeps living, a posted entry is corrected by a reversal, never deleted.
-- UPDATE and TRUNCATE stay refused for everyone.

CREATE OR REPLACE FUNCTION books.workspace_purge(p_tenant uuid) RETURNS boolean
LANGUAGE sql STABLE AS $$
  SELECT p_tenant IS NOT NULL
     AND coalesce(current_setting('owletly.purge_tenant', true), '') = p_tenant::text
     AND EXISTS (SELECT 1 FROM pg_class c WHERE c.oid = 'books.journal_lines'::regclass
                   AND pg_has_role(current_user, c.relowner, 'USAGE'))
$$;

CREATE OR REPLACE FUNCTION books.journal_line_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  IF TG_LEVEL = 'ROW' AND TG_OP = 'DELETE' THEN
    IF books.workspace_purge(OLD.tenant_id) THEN
      RETURN OLD;
    END IF;
  END IF;
  RAISE EXCEPTION USING ERRCODE = 'BK002', MESSAGE = 'posted journal lines are immutable; post a reversal instead';
END
$$;

CREATE OR REPLACE FUNCTION books.journal_entry_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
  o books.journal_entries%ROWTYPE;
  n books.journal_entries%ROWTYPE;
BEGIN
  IF TG_OP <> 'UPDATE' THEN
    IF TG_OP = 'DELETE' THEN
      IF books.workspace_purge(OLD.tenant_id) THEN
        RETURN OLD;
      END IF;
    END IF;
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

-- 0005's invoice guard, with the purge exception on DELETE
CREATE OR REPLACE FUNCTION books.invoice_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' THEN
    IF OLD.state <> 'draft' AND NOT books.workspace_purge(OLD.tenant_id) THEN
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

-- 0003's invoice line guard, with the purge exception on DELETE (the invoice row may already be gone in a purge)
CREATE OR REPLACE FUNCTION books.invoice_line_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
  v_state text;
  v_inv   uuid;
BEGIN
  IF TG_OP = 'DELETE' THEN
    IF books.workspace_purge(OLD.tenant_id) THEN
      RETURN OLD;
    END IF;
  END IF;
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
