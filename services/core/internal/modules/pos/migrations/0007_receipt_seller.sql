-- owletly pos: the receipt's seller as the customer was given it (public beta, track B9).
--
-- A counter receipt is a Mushak-6.3 VAT invoice when the selling branch has a BIN (D-1689): the seller's name, branch,
-- address, BIN, trade licence and phone. The receipt read them from stock's branch at print time, so a reprint after
-- the branch's BIN or address changed showed other seller data than the invoice the customer was given, and a sale
-- rung up before the branch registered reprinted as a VAT invoice. The sale now keeps the seller block of the receipt
-- the customer holds: the till prints its own receipt before the server answers (online or offline) and sends the
-- seller block it printed (sale input `seller`); the server keeps it. When it is not the branch as the server reads it
-- at recording (an offline sale synced after the branch changed, or a till whose copy of the branch was stale),
-- `seller_differs` flags the sale for the manager (as an oversell is, D-1680). A sale sent without a seller block (an
-- API client that prints the server's receipt) keeps the branch as read at recording. Existing rows have none (NULL):
-- their receipt reads the branch at print time, as before.
ALTER TABLE pos.sales ADD COLUMN seller jsonb
  CONSTRAINT sales_seller_ck CHECK (seller IS NULL OR jsonb_typeof(seller) = 'object');
ALTER TABLE pos.sales ADD COLUMN seller_differs boolean NOT NULL DEFAULT false;
COMMENT ON COLUMN pos.sales.seller IS 'The seller block of the customer''s receipt (workspace name, branch, address, BIN, trade licence, phone), as the till printed it; NULL = read at print time';
COMMENT ON COLUMN pos.sales.seller_differs IS 'The till printed another seller block than the branch as read when the sale was recorded: flagged for the manager';
