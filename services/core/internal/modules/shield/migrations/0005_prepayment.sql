-- owletly shield: collect the full amount of a wallet-paid order (UI review 2026-12-01). A customer who chose
-- bKash / Nagad at checkout makes sales store payment_method 'prepaid' with the whole amount due; shield now
-- requests that amount through the advance-fee flow (setting collect_prepayment) instead of auto-approving
-- an order nobody asked to pay. The attempt records mode 'prepayment'.
ALTER TABLE shield.advance_payments DROP CONSTRAINT advance_payments_mode_check;
ALTER TABLE shield.advance_payments ADD CONSTRAINT advance_payments_mode_check
  CHECK (mode IN ('delivery_charge','percent','manual','prepayment'));
