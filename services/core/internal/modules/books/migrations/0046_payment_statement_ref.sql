-- books 0046 (2026-12-25, public beta track B5): the reference the merchant's own statement shows for a payment. A
-- counter payment is record-only (D-587, D-1679): the cashier takes it on the merchant's own bKash QR or card terminal
-- and records the bKash TrxID or the terminal's approval code; pos passes it as contracts.PaymentInput.StatementRef.
-- The bank-statement matcher scores a statement line naming it (in its ref or description, as a whole word) as the
-- payment's (books.md §3.10), so importing the merchant's bKash statement or the acquirer's settlement report settles
-- the wallet and card clearing receivables line by line. ref keeps its role (the idempotency key per method).
--
-- Existing rows keep ''. No index: the matcher reaches payments through the ledger lines of the statement's account.

ALTER TABLE books.payments ADD COLUMN statement_ref text NOT NULL DEFAULT '' CHECK (length(statement_ref) <= 100);
COMMENT ON COLUMN books.payments.statement_ref IS 'The reference the merchant''s own bank or wallet statement shows for this money (bKash TrxID, card approval code); matched by the statement matcher (B5)';
