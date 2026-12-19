-- books 0044 (2026-12-18, BUG-1017): the business date an allocation was un-applied. reversed_at is the wall clock of
-- the un-apply. An allocation with no transfer entry (a payment recorded on the document's own receivable) has no
-- reversal entry either, so the historical aged report ended it on the day the un-apply was recorded: a payment partly
-- refunded on 2026-11-18 with the date 2026-11-10 left the invoice fully settled until 11-18. reversed_on is the
-- accounting date from which the allocation no longer settles the document: its reversal entry's date when it has
-- one, else the date of the refund, cancellation or order outcome that un-applied it (the payment's or credit note's
-- own date for an undated un-apply: it never settled anything).
--
-- Rows un-applied before this migration keep it NULL where no reversal entry dates them: their business date was
-- never stored, and the aged report falls back to reversed_at's Dhaka day for them, as before.

ALTER TABLE books.payment_allocations ADD COLUMN reversed_on date;
COMMENT ON COLUMN books.payment_allocations.reversed_on IS 'Business date the un-apply took effect (reversal entry date, else the refund / cancellation date); NULL while applied (BUG-1017)';

SET LOCAL app.bypass_rls = 'on'; -- the backfill touches every tenant (RLS is forced, also for the table owner)
UPDATE books.payment_allocations a SET reversed_on = r.entry_date
  FROM books.journal_entries r
 WHERE r.id = a.reversal_entry_id AND a.reversed_at IS NOT NULL AND a.reversed_on IS NULL;
