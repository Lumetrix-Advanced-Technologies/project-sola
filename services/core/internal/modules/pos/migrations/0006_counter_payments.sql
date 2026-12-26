-- owletly pos: counter payments end to end (public beta, track B5). Indexes only; no row changes.
--
-- A wallet's TrxID names one transfer of the customer's money: a second counter sale under the same bKash or Nagad
-- TrxID is refused (409 reference_taken, checked in the sale's transaction), so the lookup is indexed. Not a unique
-- index: rows recorded before B5 may repeat a reference, and the check is the sale's, not the table's.
CREATE INDEX payments_tenant_wallet_ref_idx ON pos.payments (tenant_id, method, upper(reference))
  WHERE kind = 'payment' AND method IN ('merchant_bkash_qr', 'merchant_nagad');

-- The POS day (GET /v1/pos/day, contracts.POSDays): the sessions opened on a date of the workspace, every branch.
CREATE INDEX sessions_tenant_opened_idx ON pos.sessions (tenant_id, opened_at, id);
