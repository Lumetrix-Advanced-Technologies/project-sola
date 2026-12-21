-- shield 0042 (2026-12-12, BUG-0523): the demo seed recorded its historical paid advances on the deprecated wallet rail
-- with fake wallet ids (provider_payment_id 'SEEDPAY-<order>') that no wallet knows: a refund failed at the wallet,
-- the legacy-wallet migration action listed them, and they kept shield.legacy_wallet_last_paid() (the D-1098 removal
-- check) from ever clearing on a seeded stack. They move to the payments rail without a payments attempt, as the seed
-- now writes them (a refund answers 422 refund_outside_owletly: the merchant refunds from its own wallet account),
-- and their fake wallet routes go. Only seeded rows carry the SEEDPAY- prefix; real wallet advances are untouched.
-- Numbered after 0041 (shield's sequence has gaps on purpose; forward-only).
SET LOCAL app.bypass_rls = 'on'; -- seeded rows of every tenant (RLS is forced, also for the table owner)

UPDATE shield.advance_payments
   SET rail = 'payments', provider_payment_id = NULL, updated_at = now()
 WHERE rail = 'wallet' AND provider_payment_id LIKE 'SEEDPAY-%';

DELETE FROM shield.hook_routes WHERE kind = 'wallet' AND ref LIKE 'SEEDPAY-%';
