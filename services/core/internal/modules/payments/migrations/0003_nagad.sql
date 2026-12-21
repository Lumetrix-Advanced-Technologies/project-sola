-- owletly payments: the Nagad payment adapter (ADR-0021 step 4, 2026-12-02). Nagad is available in the Bangladesh
-- country pack but disabled by default (flag payments.provider.nagad.enabled off; a founders' decision point): it
-- keeps the Nagad capability shield's advance fee had on the wallet kind. A workspace that enables it gets a
-- provider_accounts row like any rail. Applied migrations are never edited.
ALTER TABLE payments.provider_accounts DROP CONSTRAINT provider_accounts_provider_check;
ALTER TABLE payments.provider_accounts ADD CONSTRAINT provider_accounts_provider_check
  CHECK (provider IN ('bkash','stripe','nagad','simulator'));
