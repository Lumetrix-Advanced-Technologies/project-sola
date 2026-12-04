-- owletly billing (ADR-0021 Flow A: a merchant pays OWLETLY for its subscription). Tables:
--   subscriptions   one CURRENT subscription per tenant (rail + collection follow the country pack)
--   invoices        platform invoices, numbered gaplessly per rail sequence (OWL-BD-2026-000001, OWL-INT-…)
--   dunning_events  what the dunning sweep did (reminders, grace, suspension, reactivation); unique per step
--   notifications   owner-facing notices the console shows (no email infrastructure exists yet)
--   webhook_events  verified provider events already processed (dedupe on the provider's event id)
--   invoice_sequences  the per-rail, per-year counters (platform-level: no tenant_id, no RLS — see below)
-- Every tenant table carries tenant_id and is enrolled in row-level security.

CREATE TABLE billing.subscriptions (
  id                       uuid PRIMARY KEY,
  tenant_id                uuid NOT NULL,
  plan_code                text NOT NULL CHECK (plan_code ~ '^[a-z][a-z0-9_]{1,30}$'),
  pending_plan_code        text CHECK (pending_plan_code IS NULL OR pending_plan_code ~ '^[a-z][a-z0-9_]{1,30}$'),
  rail                     text NOT NULL CHECK (rail IN ('bkash', 'stripe', 'simulator')),
  collection               text NOT NULL CHECK (collection IN ('owletly_managed', 'provider_managed')),
  status                   text NOT NULL CHECK (status IN ('trialing', 'active', 'past_due', 'grace', 'suspended', 'cancelled')),
  currency                 char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  amount_minor             bigint NOT NULL CHECK (amount_minor >= 0),
  "interval"               text NOT NULL CHECK ("interval" IN ('month', 'year')),
  current_period_start     timestamptz NOT NULL,
  current_period_end       timestamptz NOT NULL CHECK (current_period_end > current_period_start),
  trial_end                timestamptz,
  cancel_at_period_end     boolean NOT NULL DEFAULT false,
  cancelled_at             timestamptz,
  provider_customer_id     text,
  provider_subscription_id text,
  checkout_ref             text,        -- the open provider checkout (Stripe Checkout Session reference), if any
  checkout_plan_code       text,        -- the plan that checkout is for
  past_due_since           timestamptz, -- when the unpaid invoice fell due (dunning day 0)
  grace_until              timestamptz, -- ops extension (billing.reactivate_tenant): no suspension before this
  suspended_at             timestamptz,
  suspended_by_billing     boolean NOT NULL DEFAULT false, -- only a billing suspension is lifted by a payment
  version                  integer NOT NULL DEFAULT 1,
  created_at               timestamptz NOT NULL,
  updated_at               timestamptz NOT NULL,
  CONSTRAINT subscriptions_one_per_tenant UNIQUE (tenant_id)
);
CREATE INDEX subscriptions_status_idx ON billing.subscriptions (status, current_period_end);
CREATE UNIQUE INDEX subscriptions_provider_sub_uq ON billing.subscriptions (rail, provider_subscription_id)
  WHERE provider_subscription_id IS NOT NULL;
CREATE INDEX subscriptions_provider_customer_idx ON billing.subscriptions (rail, provider_customer_id)
  WHERE provider_customer_id IS NOT NULL;
SELECT platform.enable_tenant_rls('billing.subscriptions');

-- Invoice numbers: "<prefix>-<year>-<6 digits>" from one counter row per (prefix, year). The counter is taken
-- with UPDATE … RETURNING inside the transaction that inserts the invoice, so a rolled-back issue rolls the
-- counter back too (gapless) and concurrent issues serialise on the row. The counter belongs to the platform
-- (one sequence per legal issuer / rail across every tenant), so it has no tenant_id and no RLS; it holds no
-- tenant data.
CREATE TABLE billing.invoice_sequences (
  prefix     text NOT NULL CHECK (prefix ~ '^[A-Z][A-Z0-9-]{1,19}$'),
  year       integer NOT NULL CHECK (year BETWEEN 2000 AND 9999),
  last_value bigint NOT NULL DEFAULT 0 CHECK (last_value >= 0),
  PRIMARY KEY (prefix, year)
);

CREATE TABLE billing.invoices (
  id                    uuid PRIMARY KEY,
  tenant_id             uuid NOT NULL,
  subscription_id       uuid NOT NULL REFERENCES billing.subscriptions (id),
  number                text NOT NULL CHECK (number ~ '^[A-Z][A-Z0-9-]{1,19}-[0-9]{4}-[0-9]{6,}$'),
  rail                  text NOT NULL CHECK (rail IN ('bkash', 'stripe', 'simulator')),
  kind                  text NOT NULL CHECK (kind IN ('subscribe', 'renewal', 'provider')),
  plan_code             text NOT NULL,
  period_start          timestamptz NOT NULL,
  period_end            timestamptz NOT NULL CHECK (period_end >= period_start),
  lines                 jsonb NOT NULL DEFAULT '[]'::jsonb,
  amount_minor          bigint NOT NULL CHECK (amount_minor >= 0),
  currency              char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  status                text NOT NULL CHECK (status IN ('draft', 'open', 'paid', 'void', 'uncollectible')),
  issued_at             timestamptz NOT NULL,
  due_at                timestamptz NOT NULL,
  paid_at               timestamptz,
  voided_at             timestamptz,
  void_reason           text,
  legal_issuer          jsonb NOT NULL,
  provider              text NOT NULL,
  provider_invoice_id   text,
  payment_attempt_id    text,         -- the provider attempt currently open for this invoice
  payment_attempts      integer NOT NULL DEFAULT 0 CHECK (payment_attempts >= 0),
  provider_pay_url      text,         -- the provider-hosted page of that attempt
  provider_pay_expires  timestamptz,
  payment_ref           text,         -- provider payment / charge id, or "manual:<reference>"
  created_at            timestamptz NOT NULL,
  updated_at            timestamptz NOT NULL,
  CONSTRAINT invoices_paid_has_time CHECK (status <> 'paid' OR paid_at IS NOT NULL),
  CONSTRAINT invoices_void_has_time CHECK (status <> 'void' OR voided_at IS NOT NULL)
);
CREATE UNIQUE INDEX invoices_number_uq ON billing.invoices (number);
CREATE UNIQUE INDEX invoices_provider_invoice_uq ON billing.invoices (provider, provider_invoice_id)
  WHERE provider_invoice_id IS NOT NULL;
CREATE INDEX invoices_tenant_issued_idx ON billing.invoices (tenant_id, issued_at DESC, id DESC);
CREATE INDEX invoices_open_idx ON billing.invoices (tenant_id, status, due_at) WHERE status = 'open';
CREATE INDEX invoices_attempt_idx ON billing.invoices (tenant_id, payment_attempt_id) WHERE payment_attempt_id IS NOT NULL;
SELECT platform.enable_tenant_rls('billing.invoices');

CREATE TABLE billing.dunning_events (
  id              uuid PRIMARY KEY,
  tenant_id       uuid NOT NULL,
  subscription_id uuid NOT NULL REFERENCES billing.subscriptions (id),
  invoice_id      uuid REFERENCES billing.invoices (id),
  kind            text NOT NULL CHECK (kind IN ('reminder', 'past_due', 'grace', 'suspended', 'suspension_skipped',
                                                'reactivated', 'payment_failed', 'trial_ending', 'trial_ended')),
  step            integer NOT NULL DEFAULT 0 CHECK (step >= 0), -- days after the due date (reminders) or trial end
  dedupe_key      text NOT NULL,
  details         jsonb NOT NULL DEFAULT '{}'::jsonb,
  occurred_at     timestamptz NOT NULL,
  CONSTRAINT dunning_events_dedupe UNIQUE (tenant_id, dedupe_key)
);
CREATE INDEX dunning_events_tenant_idx ON billing.dunning_events (tenant_id, occurred_at DESC);
SELECT platform.enable_tenant_rls('billing.dunning_events');

CREATE TABLE billing.notifications (
  id            uuid PRIMARY KEY,
  tenant_id     uuid NOT NULL,
  kind          text NOT NULL CHECK (kind ~ '^[a-z][a-z0-9_]{1,40}$'),
  severity      text NOT NULL CHECK (severity IN ('info', 'warning', 'critical')),
  title         text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
  body          text NOT NULL CHECK (length(body) <= 2000),
  invoice_id    uuid REFERENCES billing.invoices (id),
  recipients    uuid[] NOT NULL DEFAULT '{}', -- the workspace owners at the time (contracts.Workspace.Owners)
  dedupe_key    text,
  created_at    timestamptz NOT NULL,
  dismissed_at  timestamptz
);
CREATE UNIQUE INDEX notifications_dedupe_uq ON billing.notifications (tenant_id, dedupe_key) WHERE dedupe_key IS NOT NULL;
CREATE INDEX notifications_tenant_idx ON billing.notifications (tenant_id, created_at DESC, id DESC);
SELECT platform.enable_tenant_rls('billing.notifications');

CREATE TABLE billing.webhook_events (
  id           uuid PRIMARY KEY,
  tenant_id    uuid NOT NULL,
  provider     text NOT NULL CHECK (length(provider) BETWEEN 1 AND 40),
  event_id     text NOT NULL CHECK (length(event_id) BETWEEN 1 AND 255),
  type         text NOT NULL,
  outcome      text NOT NULL,
  received_at  timestamptz NOT NULL
);
-- Provider event ids are globally unique per provider: a replay (or a copy delivered for another tenant) is
-- refused by this index whatever the tenant.
CREATE UNIQUE INDEX webhook_events_provider_event_uq ON billing.webhook_events (provider, event_id);
SELECT platform.enable_tenant_rls('billing.webhook_events');
