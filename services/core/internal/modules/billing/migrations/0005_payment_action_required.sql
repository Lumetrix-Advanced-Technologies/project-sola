-- owletly billing 0005: provider-collected renewals that wait for the customer (BUG-0567, 2026-12-03).
--
-- When a card renewal on Stripe Billing needs the cardholder to authenticate (3-D Secure: the issuer asks, the
-- PaymentIntent is requires_action), Stripe sends invoice.payment_action_required (with invoice.payment_failed).
-- Billing now records it on the mirrored invoice and shows the owner Stripe's hosted invoice page, where the payment
-- is confirmed. Likely more frequent for Bangladeshi cards on the card contingency rail (D-586), which is dormant.
--
--   invoices.action_required_at  when the provider said the invoice's payment waits for the customer (NULL = it does
--                                not); cleared when the invoice is paid or voided
--   invoices.action_url          the provider's hosted invoice page the owner confirms the payment on (pulled from
--                                the provider before it is stored, D-057); never card data
--   dunning_events.kind          + 'action_required'
--
-- Applied migrations are never edited.

ALTER TABLE billing.invoices
  ADD COLUMN action_required_at timestamptz,
  ADD COLUMN action_url text CHECK (action_url IS NULL OR (length(action_url) BETWEEN 1 AND 2000 AND action_url ~ '^https?://[^\s]+$'));

ALTER TABLE billing.dunning_events DROP CONSTRAINT dunning_events_kind_check;
ALTER TABLE billing.dunning_events ADD CONSTRAINT dunning_events_kind_check
  CHECK (kind IN ('reminder', 'past_due', 'grace', 'suspended', 'suspension_skipped', 'reactivated', 'payment_failed',
                  'trial_ending', 'trial_ended', 'action_required'));
