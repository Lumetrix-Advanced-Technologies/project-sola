-- owletly billing 0006 (Phase 2, founders' answers of 2026-12-07; ADR-0026 §5, alpha-plan P2a-P2e):
--
--   subscription_items        per-module billing (B-10, NEW-7, P2-05): the modules a workspace pays for on the modular
--                             plan ("modules"), one row per module; status active (entitled and billed), removing
--                             (entitled until remove_at = the period end, not billed again: a downgrade at the period
--                             end, P2-09 "like Claude's") or scheduled (starts with the next period: a workspace on a
--                             legacy ladder plan moving to modules keeps its paid period). Tenant table, forced RLS.
--   subscriptions (columns)   opted_out: free modules the owner switched off (owlEDU is free and optional, B-10);
--                             pilot_until: the real-merchant pilot (Q-7) discount applies to periods starting before it;
--                             checkout_session_id / checkout_url / checkout_expires_at / checkout_amount_minor: the open
--                             provider checkout, reused while it is valid for the same plan and amount (BUG-0571)
--   invoices.kind             + 'upgrade': the prorated charge of modules added during a paid period (P2-09)
--   payment_refunds           money Owletly must give back: a duplicate subscription payment or a capture on a closed
--                             invoice, refunded to the paying wallet or card unless the merchant asks in writing for a
--                             credit (P2-09 option 1, BUG-0571). Tenant table, forced RLS.
--   fx_proposals              month-end rates fetched from the Reserve Bank of Australia and Bangladesh Bank, waiting for
--                             a person to approve them before they enter fx_rates (P2-08, human in the loop).
--                             Platform-level like fx_rates: no tenant_id, no tenant data, no RLS.
--   revenue_months            months closed by a person after the rates were approved, with the AUD totals per holder
--                             frozen at closing (P2-08). Platform-level, aggregates only, no RLS.
--
-- Applied migrations are never edited.

CREATE TABLE billing.subscription_items (
  id                 uuid PRIMARY KEY,
  tenant_id          uuid NOT NULL,
  subscription_id    uuid NOT NULL REFERENCES billing.subscriptions (id),
  code               text NOT NULL CHECK (code ~ '^[a-z][a-z0-9_]{1,30}$'),
  status             text NOT NULL CHECK (status IN ('active', 'removing', 'scheduled')),
  unit_amount_minor  bigint NOT NULL CHECK (unit_amount_minor >= 0), -- catalogue list price per interval when added
  currency           char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  source             text NOT NULL CHECK (source IN ('checkout', 'upgrade', 'migration', 'operator', 'provider')),
  added_at           timestamptz NOT NULL,
  remove_at          timestamptz,
  created_at         timestamptz NOT NULL,
  updated_at         timestamptz NOT NULL,
  CONSTRAINT subscription_items_removing_has_time CHECK (status <> 'removing' OR remove_at IS NOT NULL),
  CONSTRAINT subscription_items_one_per_module UNIQUE (tenant_id, code)
);
CREATE INDEX subscription_items_sub_idx ON billing.subscription_items (tenant_id, subscription_id);
SELECT platform.enable_tenant_rls('billing.subscription_items');

ALTER TABLE billing.subscriptions
  ADD COLUMN opted_out text[] NOT NULL DEFAULT '{}',
  ADD COLUMN pilot_until timestamptz,
  ADD COLUMN checkout_session_id text CHECK (checkout_session_id IS NULL OR length(checkout_session_id) BETWEEN 1 AND 255),
  ADD COLUMN checkout_url text CHECK (checkout_url IS NULL OR (length(checkout_url) BETWEEN 1 AND 2000 AND checkout_url ~ '^https?://[^\s]+$')),
  ADD COLUMN checkout_expires_at timestamptz,
  ADD COLUMN checkout_amount_minor bigint CHECK (checkout_amount_minor IS NULL OR checkout_amount_minor >= 0);

ALTER TABLE billing.invoices DROP CONSTRAINT invoices_kind_check;
ALTER TABLE billing.invoices ADD CONSTRAINT invoices_kind_check CHECK (kind IN ('subscribe', 'renewal', 'provider', 'upgrade'));

CREATE TABLE billing.payment_refunds (
  id                  uuid PRIMARY KEY,
  tenant_id           uuid NOT NULL,
  invoice_id          uuid REFERENCES billing.invoices (id),
  reason              text NOT NULL CHECK (reason IN ('duplicate_subscription', 'closed_invoice')),
  provider            text NOT NULL CHECK (provider IN ('bkash', 'nagad', 'stripe', 'simulator')),
  payment_ref         text NOT NULL CHECK (length(payment_ref) BETWEEN 1 AND 255),
  provider_subscription_id text,
  amount_minor        bigint NOT NULL CHECK (amount_minor > 0),
  currency            char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  -- pending: to refund; refunded: the provider confirmed; manual_required: refund in the provider's panel (Nagad has no
  -- refund API) and record it; credit_requested: the merchant asked in writing for a credit instead (P2-09); failed:
  -- the provider refused (retried by an operator)
  status              text NOT NULL CHECK (status IN ('pending', 'refunded', 'manual_required', 'credit_requested', 'failed')),
  provider_refund_id  text,
  written_request_ref text CHECK (written_request_ref IS NULL OR length(written_request_ref) BETWEEN 3 AND 160),
  failure             text CHECK (failure IS NULL OR length(failure) <= 300),
  attempts            integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  resolved_at         timestamptz,
  resolved_by         text,
  created_at          timestamptz NOT NULL,
  updated_at          timestamptz NOT NULL,
  CONSTRAINT payment_refunds_credit_needs_request CHECK (status <> 'credit_requested' OR written_request_ref IS NOT NULL)
);
-- one refund per captured payment (a redelivered webhook or a repeated pull never refunds twice)
CREATE UNIQUE INDEX payment_refunds_payment_uq ON billing.payment_refunds (tenant_id, provider, payment_ref);
CREATE INDEX payment_refunds_open_idx ON billing.payment_refunds (status, created_at) WHERE status IN ('pending', 'failed', 'manual_required');
SELECT platform.enable_tenant_rls('billing.payment_refunds');

CREATE TABLE billing.fx_proposals (
  id            uuid PRIMARY KEY,
  month         char(7) NOT NULL CHECK (month ~ '^[0-9]{4}-(0[1-9]|1[0-2])$'),
  from_currency char(3) NOT NULL CHECK (from_currency ~ '^[A-Z]{3}$'),
  to_currency   char(3) NOT NULL CHECK (to_currency ~ '^[A-Z]{3}$'),
  rate          numeric(18,8) NOT NULL CHECK (rate > 0),
  as_of         date NOT NULL,
  source        text NOT NULL CHECK (length(source) BETWEEN 2 AND 200),
  source_detail jsonb NOT NULL DEFAULT '{}'::jsonb, -- the published figures the rate was derived from
  status        text NOT NULL CHECK (status IN ('proposed', 'approved', 'rejected')),
  fetched_at    timestamptz NOT NULL,
  reviewed_by   text,
  reviewed_at   timestamptz,
  review_note   text CHECK (review_note IS NULL OR length(review_note) <= 500),
  CONSTRAINT fx_proposals_pair_differs CHECK (from_currency <> to_currency),
  CONSTRAINT fx_proposals_reviewed CHECK (status = 'proposed' OR (reviewed_by IS NOT NULL AND reviewed_at IS NOT NULL))
);
-- one live proposal per month and pair (a refetch replaces a proposed one; approved / rejected ones are history)
CREATE UNIQUE INDEX fx_proposals_open_uq ON billing.fx_proposals (month, from_currency, to_currency) WHERE status = 'proposed';
CREATE INDEX fx_proposals_month_idx ON billing.fx_proposals (month, fetched_at DESC);

CREATE TABLE billing.revenue_months (
  month              char(7) PRIMARY KEY CHECK (month ~ '^[0-9]{4}-(0[1-9]|1[0-2])$'),
  reporting_currency char(3) NOT NULL CHECK (reporting_currency ~ '^[A-Z]{3}$'),
  closed_at          timestamptz NOT NULL,
  closed_by          text NOT NULL CHECK (length(closed_by) BETWEEN 1 AND 200),
  note               text CHECK (note IS NULL OR length(note) <= 500),
  rates              jsonb NOT NULL DEFAULT '[]'::jsonb, -- the approved rates used
  totals             jsonb NOT NULL DEFAULT '{}'::jsonb  -- the reporting-currency total and per-holder figures at closing
);
