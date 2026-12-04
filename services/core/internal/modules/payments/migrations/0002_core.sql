-- owletly payments (ADR-0021 Flow B: shopper → merchant). Owned by the payments team.
-- Money is integer minor units + ISO 4217 (ADR-0007). No card data is ever stored: only provider ids, brand,
-- last four digits and expiry (SAQ A). No raw webhook bodies are stored: only a SHA-256 digest (no PII).

-- One row per (tenant, provider): the merchant's own account on the rail (bKash merchant credentials, Stripe
-- Connect Express account acct_…). The merchant is the merchant of record; Owletly never holds the money.
CREATE TABLE payments.provider_accounts (
  id                  uuid PRIMARY KEY,
  tenant_id           uuid NOT NULL,
  provider            text NOT NULL CHECK (provider IN ('bkash','stripe','simulator')),
  mode                text NOT NULL CHECK (mode IN ('simulator','test','live')),
  status              text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','active','restricted','disabled')),
  external_account_id text CHECK (external_account_id IS NULL OR length(external_account_id) BETWEEN 1 AND 100),
  charges_enabled     boolean NOT NULL DEFAULT false,
  payouts_enabled     boolean NOT NULL DEFAULT false,
  details_submitted   boolean NOT NULL DEFAULT false,
  capabilities        jsonb NOT NULL DEFAULT '{}'::jsonb,   -- the adapter's Capabilities (display)
  requirements        jsonb NOT NULL DEFAULT '[]'::jsonb,   -- onboarding fields still due (names only)
  country             text,
  default_currency    text,
  connected_at        timestamptz,                          -- first time it could take charges
  disconnected_at     timestamptz,
  last_synced_at      timestamptz,
  last_error          text,
  created_at          timestamptz NOT NULL,
  updated_at          timestamptz NOT NULL,
  version             int NOT NULL DEFAULT 1,
  UNIQUE (tenant_id, provider)
);
-- a connected account belongs to exactly one workspace (enforced across tenants: unique indexes ignore RLS)
CREATE UNIQUE INDEX provider_accounts_external_uq ON payments.provider_accounts (provider, external_account_id)
  WHERE external_account_id IS NOT NULL;
SELECT platform.enable_tenant_rls('payments.provider_accounts');

-- A payment attempt: one try at collecting a payment for (purpose, ref). The ADR-0021 state machine plus
-- `cancelled` (the payer gave up, or the caller cancelled an open attempt).
CREATE TABLE payments.attempts (
  id                    uuid PRIMARY KEY,
  tenant_id             uuid NOT NULL,
  number                int NOT NULL CHECK (number BETWEEN 1 AND 9999),  -- <attempt> of the provider idempotency key
  purpose               text NOT NULL CHECK (purpose IN ('order_prepayment','advance_fee')),
  ref_type              text NOT NULL CHECK (ref_type ~ '^[a-z][a-z0-9]*\.[a-z][a-z0-9_]*$'),
  ref_id                uuid NOT NULL,
  provider              text NOT NULL,
  mode                  text NOT NULL CHECK (mode IN ('simulator','test','live')),
  provider_ref          text,          -- the provider's attempt id: Checkout Session cs_…, bKash paymentID, simpay_…
  provider_payment_id   text,          -- Stripe PaymentIntent pi_… (= provider_ref for bKash)
  provider_charge_id    text,          -- Stripe ch_…, bKash trxID
  status                text NOT NULL CHECK (status IN ('created','requires_action','authorised','captured',
                          'partially_refunded','refunded','disputed','failed','expired','voided','cancelled')),
  amount_minor          bigint NOT NULL CHECK (amount_minor > 0),
  currency              text NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  captured_minor        bigint NOT NULL DEFAULT 0 CHECK (captured_minor >= 0),
  refunded_minor        bigint NOT NULL DEFAULT 0 CHECK (refunded_minor >= 0),
  dispute_lost_minor    bigint NOT NULL DEFAULT 0 CHECK (dispute_lost_minor >= 0),
  fee_minor             bigint,        -- provider fee, when reported
  application_fee_minor bigint NOT NULL DEFAULT 0 CHECK (application_fee_minor >= 0), -- Owletly platform fee (Connect)
  net_minor             bigint,        -- captured − fee, when the fee is known
  settlement            jsonb,         -- provider settlement-currency view {gross, fee, net, exchange_rate} (FX)
  next_action           jsonb NOT NULL DEFAULT '{"type":"none"}'::jsonb,
  payment_method        jsonb,         -- display only: {type, brand, last4, exp_month, exp_year}
  description           text NOT NULL DEFAULT '',
  return_url            text NOT NULL CHECK (length(return_url) BETWEEN 1 AND 2000),
  cancel_url            text CHECK (cancel_url IS NULL OR length(cancel_url) <= 2000),
  idempotency_key       text NOT NULL CHECK (length(idempotency_key) BETWEEN 1 AND 200),
  request_hash          text NOT NULL,  -- fingerprint of the request (same key + different request → 422)
  provider_idem_key     text NOT NULL,  -- owletly:<tenant>:<purpose>:<ref>:<attempt>
  failure_code          text,
  failure_message       text,
  expires_at            timestamptz,
  authorised_at         timestamptz,
  captured_at           timestamptz,
  finished_at           timestamptz,    -- reached a final status
  last_synced_at        timestamptz,    -- last pull from the provider
  sync_failures         int NOT NULL DEFAULT 0,
  late_capture          boolean NOT NULL DEFAULT false, -- money captured after Owletly had closed the attempt
  created_by            text NOT NULL DEFAULT '',
  created_at            timestamptz NOT NULL,
  updated_at            timestamptz NOT NULL,
  version               int NOT NULL DEFAULT 1,
  CHECK (captured_minor <= amount_minor),
  CHECK (refunded_minor + dispute_lost_minor <= captured_minor),
  UNIQUE (tenant_id, idempotency_key),
  UNIQUE (tenant_id, purpose, ref_type, ref_id, number)
);
CREATE UNIQUE INDEX attempts_provider_ref_uq ON payments.attempts (provider, provider_ref) WHERE provider_ref IS NOT NULL;
CREATE INDEX attempts_provider_payment_idx ON payments.attempts (provider, provider_payment_id) WHERE provider_payment_id IS NOT NULL;
CREATE INDEX attempts_tenant_created_idx ON payments.attempts (tenant_id, created_at DESC, id DESC);
CREATE INDEX attempts_tenant_ref_idx ON payments.attempts (tenant_id, ref_type, ref_id);
CREATE INDEX attempts_open_idx ON payments.attempts (tenant_id, expires_at)
  WHERE status IN ('created','requires_action','authorised');
SELECT platform.enable_tenant_rls('payments.attempts');

-- Refunds of a captured attempt (one pending refund per attempt at a time).
CREATE TABLE payments.refunds (
  id                 uuid PRIMARY KEY,
  tenant_id          uuid NOT NULL,
  attempt_id         uuid NOT NULL REFERENCES payments.attempts (id),
  seq                int NOT NULL CHECK (seq BETWEEN 1 AND 999),  -- op "refund-<seq>" of the provider idempotency key
  provider_refund_id text,
  amount_minor       bigint NOT NULL CHECK (amount_minor > 0),
  currency           text NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  status             text NOT NULL CHECK (status IN ('pending','succeeded','failed')),
  origin             text NOT NULL DEFAULT 'owletly' CHECK (origin IN ('owletly','provider')), -- provider: made outside Owletly
  reason             text NOT NULL DEFAULT '',
  failure_code       text,
  requested_by       text NOT NULL DEFAULT '',
  created_at         timestamptz NOT NULL,
  updated_at         timestamptz NOT NULL,
  completed_at       timestamptz,
  UNIQUE (attempt_id, seq)
);
CREATE UNIQUE INDEX refunds_one_pending ON payments.refunds (attempt_id) WHERE status = 'pending';
CREATE INDEX refunds_tenant_created_idx ON payments.refunds (tenant_id, created_at DESC);
SELECT platform.enable_tenant_rls('payments.refunds');

-- Provider webhooks as received (verified or as hints), deduplicated by the provider's event id. Only a digest of
-- the body is kept: no raw payload, no PII, no card data.
CREATE TABLE payments.webhook_events (
  id             uuid PRIMARY KEY,
  tenant_id      uuid NOT NULL,
  provider       text NOT NULL,
  event_id       text NOT NULL CHECK (length(event_id) BETWEEN 1 AND 255),
  type           text NOT NULL,       -- normalised (payment.succeeded, dispute.opened, …)
  provider_type  text NOT NULL DEFAULT '',
  verified       boolean NOT NULL,    -- false: an unsigned hint that was pulled to verify (D-057)
  account        text,                -- Stripe connected account
  object_ref     text,                -- the provider object the event is about (cs_, pi_, paymentID, acct_, po_)
  attempt_id     uuid,
  payload_digest text NOT NULL,       -- hex SHA-256 of the raw body (or of the query for redirect callbacks)
  status         text NOT NULL CHECK (status IN ('received','processed','ignored','failed')),
  error          text,
  process_count  int NOT NULL DEFAULT 0,
  received_at    timestamptz NOT NULL,
  processed_at   timestamptz
);
CREATE UNIQUE INDEX webhook_events_uq ON payments.webhook_events (provider, event_id);
CREATE INDEX webhook_events_tenant_idx ON payments.webhook_events (tenant_id, received_at DESC);
SELECT platform.enable_tenant_rls('payments.webhook_events');

-- Payouts to the merchant's bank with their fees (books posts them from payments.settlement.recorded).
CREATE TABLE payments.settlements (
  id                     uuid PRIMARY KEY,
  tenant_id              uuid NOT NULL,
  provider               text NOT NULL,
  provider_settlement_id text NOT NULL,
  status                 text NOT NULL,
  currency               text NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  gross_minor            bigint NOT NULL,
  fee_minor              bigint NOT NULL,
  net_minor              bigint NOT NULL,
  arrival_date           timestamptz,
  provider_created_at    timestamptz,
  line_count             int NOT NULL DEFAULT 0,
  recorded_at            timestamptz NOT NULL,
  updated_at             timestamptz NOT NULL,
  UNIQUE (tenant_id, provider, provider_settlement_id)
);
CREATE INDEX settlements_tenant_idx ON payments.settlements (tenant_id, provider_created_at DESC, id DESC);
SELECT platform.enable_tenant_rls('payments.settlements');

CREATE TABLE payments.settlement_lines (
  id            uuid PRIMARY KEY,
  tenant_id     uuid NOT NULL,
  settlement_id uuid NOT NULL REFERENCES payments.settlements (id) ON DELETE CASCADE,
  line_no       int NOT NULL,
  type          text NOT NULL CHECK (type IN ('charge','refund','dispute','fee','adjustment')),
  attempt_id    uuid,
  payment_ref   text,
  source_ref    text,
  gross_minor   bigint NOT NULL,
  fee_minor     bigint NOT NULL,
  net_minor     bigint NOT NULL,
  currency      text NOT NULL,
  UNIQUE (settlement_id, line_no)
);
SELECT platform.enable_tenant_rls('payments.settlement_lines');

-- Chargebacks (international cards).
CREATE TABLE payments.disputes (
  id                  uuid PRIMARY KEY,
  tenant_id           uuid NOT NULL,
  attempt_id          uuid NOT NULL REFERENCES payments.attempts (id),
  provider            text NOT NULL,
  provider_dispute_id text NOT NULL,
  status              text NOT NULL CHECK (status IN ('open','won','lost','closed')),
  provider_status     text NOT NULL DEFAULT '',
  reason              text NOT NULL DEFAULT '',
  amount_minor        bigint NOT NULL CHECK (amount_minor >= 0),
  currency            text NOT NULL,
  opened_at           timestamptz NOT NULL,
  closed_at           timestamptz,
  created_at          timestamptz NOT NULL,
  updated_at          timestamptz NOT NULL,
  UNIQUE (tenant_id, provider, provider_dispute_id)
);
CREATE INDEX disputes_tenant_idx ON payments.disputes (tenant_id, opened_at DESC, id DESC);
SELECT platform.enable_tenant_rls('payments.disputes');

-- ---------------------------------------------------------------------------------------------
-- SECURITY DEFINER routing (providers post one global webhook without our tenant; workers sweep across
-- tenants). Only tenant ids leave these functions, never row data.
-- ---------------------------------------------------------------------------------------------

-- The tenant owning a provider attempt id (cs_…, bKash paymentID, simpay_…) or PaymentIntent id.
CREATE FUNCTION payments.route_attempt(p_provider text, p_ref text)
RETURNS uuid
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT tenant_id FROM payments.attempts
   WHERE provider = p_provider AND (provider_ref = p_ref OR provider_payment_id = p_ref)
   ORDER BY created_at LIMIT 1
$$;

-- The tenant owning a connected account (acct_…).
CREATE FUNCTION payments.route_account(p_provider text, p_account text)
RETURNS uuid
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT tenant_id FROM payments.provider_accounts WHERE provider = p_provider AND external_account_id = p_account
$$;

-- Tenants with work for a periodic job:
--   expire      open attempts past their expiry
--   reconcile   open attempts or pending refunds not pulled since p_cutoff
--   connect     Stripe connected accounts not disabled
--   settlements provider accounts that may report payouts
CREATE FUNCTION payments.due_tenants(p_kind text, p_now timestamptz, p_cutoff timestamptz, p_limit int)
RETURNS TABLE (tenant_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT DISTINCT t.tenant_id FROM (
    SELECT a.tenant_id FROM payments.attempts a
     WHERE p_kind = 'expire' AND a.status IN ('created','requires_action','authorised') AND a.expires_at <= p_now
    UNION ALL
    SELECT a.tenant_id FROM payments.attempts a
     WHERE p_kind = 'reconcile' AND a.status IN ('created','requires_action','authorised')
       AND a.created_at <= p_cutoff AND coalesce(a.last_synced_at, a.created_at) <= p_cutoff
    UNION ALL
    SELECT r.tenant_id FROM payments.refunds r
     WHERE p_kind = 'reconcile' AND r.status = 'pending' AND r.updated_at <= p_cutoff
    UNION ALL
    SELECT p.tenant_id FROM payments.provider_accounts p
     WHERE p_kind = 'connect' AND p.provider = 'stripe' AND p.external_account_id IS NOT NULL AND p.status <> 'disabled'
    UNION ALL
    SELECT p.tenant_id FROM payments.provider_accounts p
     WHERE p_kind = 'settlements' AND p.status = 'active'
  ) t
  LIMIT greatest(1, least(p_limit, 5000))
$$;

-- Health aggregates (counts only).
CREATE FUNCTION payments.health_counts(p_now timestamptz)
RETURNS TABLE (open_attempts bigint, overdue_attempts bigint, pending_refunds bigint, failed_webhooks bigint, open_disputes bigint)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT (SELECT count(*) FROM payments.attempts WHERE status IN ('created','requires_action','authorised')),
         (SELECT count(*) FROM payments.attempts WHERE status IN ('created','requires_action','authorised')
            AND expires_at < p_now - interval '15 minutes'),
         (SELECT count(*) FROM payments.refunds WHERE status = 'pending'),
         (SELECT count(*) FROM payments.webhook_events WHERE status = 'failed'),
         (SELECT count(*) FROM payments.disputes WHERE status = 'open')
$$;

REVOKE ALL ON FUNCTION payments.route_attempt(text, text) FROM PUBLIC;
REVOKE ALL ON FUNCTION payments.route_account(text, text) FROM PUBLIC;
REVOKE ALL ON FUNCTION payments.due_tenants(text, timestamptz, timestamptz, int) FROM PUBLIC;
REVOKE ALL ON FUNCTION payments.health_counts(timestamptz) FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA payments).
