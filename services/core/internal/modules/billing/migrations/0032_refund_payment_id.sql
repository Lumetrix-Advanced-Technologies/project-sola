-- billing 0032 (2026-12-08, money review of the alpha's phases 1-2): the provider's own id of the payment a refund
-- gives back. A refund is deduplicated by the payment's charge reference (payment_ref: what closed or was captured for
-- the invoice; bKash's trxID), but bKash refunds by its paymentID, so refunding by the trxID always failed. The job
-- refunds by provider_payment_id when it is set (older rows: payment_ref, as before).
-- Numbered apart from billing's own sequence on purpose (parallel work; forward-only, gaps allowed).
ALTER TABLE billing.payment_refunds
  ADD COLUMN provider_payment_id text CHECK (provider_payment_id IS NULL OR length(provider_payment_id) BETWEEN 1 AND 255);
