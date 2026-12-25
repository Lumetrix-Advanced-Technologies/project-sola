-- owletly books 0045 (2026-12-23, public beta track B1): the branch dimension on the ledger. Forward-only.
--
-- journal_entries.branch_id is filled by the writing command: PostInput.BranchID — the order's branch on every
-- posting an order event drives (invoice, COGS, COD, credit note, return fee), the operation's branch on a
-- stock.move.completed posting, the origin's on a reversal or a credit note, the workspace's default branch
-- (contracts.DefaultBranchID) on everything else (manual entries, payments, bank lines). No FK across schemas (D-048).
--
-- journal_lines.branch_id is the ONE column of the branch dimension a TRIGGER fills, for the same reason
-- company_id and entry_date already are: lines are immutable rows that reports read without joining the header
-- (journal_lines_account_date_idx), so the existing BEFORE INSERT trigger copies the entry's branch onto each line
-- (and refuses a line whose entry has none). The backfill of history disables the immutability trigger for its one
-- statement, inside this transaction only.
--
-- Backfill: every existing entry, line and invoice goes to its workspace's default branch, whose id is
-- platform.default_branch_id(tenant_id) (platform 0005) — deterministic, so books needs no read of stock's schema
-- (books migrates BEFORE stock) and stock's migration creates that branch under the same id.
SET LOCAL app.bypass_rls = 'on'; -- the backfill touches every tenant (RLS is forced, also for the table owner)

ALTER TABLE books.journal_entries ADD COLUMN branch_id uuid;
UPDATE books.journal_entries SET branch_id = platform.default_branch_id(tenant_id) WHERE branch_id IS NULL;
ALTER TABLE books.journal_entries ALTER COLUMN branch_id SET NOT NULL;
CREATE INDEX journal_entries_branch_idx ON books.journal_entries (tenant_id, company_id, branch_id, entry_date DESC);
COMMENT ON COLUMN books.journal_entries.branch_id IS 'The branch (stock.branches, no FK) the entry is reported under; the default branch unless the source names one';

ALTER TABLE books.journal_lines ADD COLUMN branch_id uuid;
ALTER TABLE books.journal_lines DISABLE TRIGGER journal_lines_immutable;
UPDATE books.journal_lines l SET branch_id = e.branch_id FROM books.journal_entries e WHERE e.id = l.entry_id AND l.branch_id IS NULL;
ALTER TABLE books.journal_lines ENABLE TRIGGER journal_lines_immutable;
ALTER TABLE books.journal_lines ALTER COLUMN branch_id SET NOT NULL;
CREATE INDEX journal_lines_branch_idx ON books.journal_lines (tenant_id, company_id, branch_id, account_id, entry_date);
COMMENT ON COLUMN books.journal_lines.branch_id IS 'Denormalised from the entry by the before-insert trigger (reports filter lines by branch without the header)';

-- The line trigger copies the entry's branch along with its company and date.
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
  NEW.branch_id := e.branch_id;
  RETURN NEW;
END
$$;

-- Invoices remember the branch their entry posts under (an order invoice: the order's branch; a credit note: its
-- invoice's), so a draft posted later still lands in the right branch.
ALTER TABLE books.invoices ADD COLUMN branch_id uuid;
UPDATE books.invoices SET branch_id = platform.default_branch_id(tenant_id) WHERE branch_id IS NULL;
ALTER TABLE books.invoices ALTER COLUMN branch_id SET NOT NULL;
COMMENT ON COLUMN books.invoices.branch_id IS 'The branch the invoice (and its entry) belongs to: the order''s, the origin invoice''s, else the default branch';
