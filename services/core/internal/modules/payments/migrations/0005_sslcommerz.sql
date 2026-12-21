-- owletly payments: the SSLCommerz payment adapter — the Bangladesh card contingency of D-585 / D-586 (founders,
-- 2026-12-03), built DORMANT: offered to Bangladeshi workspaces only while the operator flag
-- payments.bd_card_contingency is on. A workspace that connects its own SSLCommerz store gets a provider_accounts row
-- like any rail. No new table (attempts, refunds and webhook events already carry the provider name as text), so no
-- new RLS policy is needed. Applied migrations are never edited.
ALTER TABLE payments.provider_accounts DROP CONSTRAINT provider_accounts_provider_check;
ALTER TABLE payments.provider_accounts ADD CONSTRAINT provider_accounts_provider_check
  CHECK (provider IN ('bkash','stripe','nagad','sslcommerz','simulator'));
