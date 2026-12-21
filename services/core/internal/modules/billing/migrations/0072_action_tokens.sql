-- owletly billing 0072 (2026-12-11; ADR-0027 action tokens, founders' D-1121 and D-1124):
--
--   workspace_tiers      the v2 product tiers a workspace holds (one row per product: Free start, Pay as you go, a plan or
--                        an add-on), with the plan's token period. Filled from the v1 subscription (migration), by an
--                        operator, or at the start of a workspace. Tenant table, forced RLS.
--   token_buckets        one per grant of tokens (free start, ops grant, plan period, pack) with what is left, when it
--                        expires and its value (net of tax, for the deferred revenue of prepaid tokens). Tenant table,
--                        forced RLS. tokens_left never goes below zero.
--   token_ledger         APPEND-ONLY (triggers refuse UPDATE and DELETE for every role, except the owner's marked
--                        whole-workspace purge, as books 0042): every grant, consumption,
--                        reservation, settlement, release, expiry, adjustment, refund, debt and shadow refusal, with
--                        the value recognised. Unique on (tenant, kind, action, action id, bucket): a retried action is
--                        never charged twice. Action codes, counts and opaque ids only: never message content, a phone
--                        number or shopper data (D-746). Tenant table, forced RLS.
--   token_reservations   tokens held by an action whose size is known at its end (calls, broadcasts, live sessions);
--                        released when they expire. Tenant table, forced RLS.
--   token_grant_requests ops grants above the second-approver threshold wait here for a second operator. Tenant table,
--                        forced RLS.
--   invoices.kind        + 'tokens' (a token pack bought by bKash, Nagad or card; the bucket is created when it is paid)
--
-- Tokens are a prepayment for Owletly's own services only: not money, not transferable, not redeemable for cash (D-587).
-- Applied migrations are never edited.

CREATE TABLE billing.workspace_tiers (
  id            uuid PRIMARY KEY,
  tenant_id     uuid NOT NULL,
  product       text NOT NULL CHECK (product ~ '^[a-z][a-z0-9_]{1,30}$'),
  tier          text NOT NULL CHECK (tier ~ '^[a-z][a-z0-9_]{1,30}$'),
  kind          text NOT NULL CHECK (kind IN ('free', 'payg', 'plan', 'add_on')),
  quantity      integer NOT NULL DEFAULT 1 CHECK (quantity BETWEEN 1 AND 1000),
  -- default: started with the workspace; migration: mapped from the v1 subscription (kept in step with it);
  -- operator: set by an operator (never changed by the mapping); purchase: bought; pilot / alpha: the programmes
  source        text NOT NULL CHECK (source IN ('default', 'migration', 'operator', 'purchase', 'pilot', 'alpha')),
  started_at    timestamptz NOT NULL,
  -- a plan's current token period (monthly, also for yearly plans); NULL for other kinds
  period_start  timestamptz,
  period_end    timestamptz,
  created_at    timestamptz NOT NULL,
  updated_at    timestamptz NOT NULL,
  CONSTRAINT workspace_tiers_period CHECK ((period_start IS NULL) = (period_end IS NULL) AND (period_end IS NULL OR period_end > period_start)),
  CONSTRAINT workspace_tiers_one_per_product UNIQUE (tenant_id, product)
);
CREATE INDEX workspace_tiers_period_idx ON billing.workspace_tiers (period_end) WHERE kind = 'plan';
SELECT platform.enable_tenant_rls('billing.workspace_tiers');

CREATE TABLE billing.token_buckets (
  id                uuid PRIMARY KEY,
  tenant_id         uuid NOT NULL,
  source            text NOT NULL CHECK (source IN ('free_start', 'grant', 'plan', 'pack')),
  product           text CHECK (product IS NULL OR product ~ '^[a-z][a-z0-9_]{1,30}$'),
  tier              text CHECK (tier IS NULL OR tier ~ '^[a-z][a-z0-9_]{1,30}$'),
  pack              text CHECK (pack IS NULL OR pack ~ '^[a-z][a-z0-9_]{1,30}$'),
  period_start      timestamptz,
  period_end        timestamptz,
  tokens_granted    bigint NOT NULL CHECK (tokens_granted >= 0),
  tokens_left       bigint NOT NULL CHECK (tokens_left >= 0),
  -- value: the net amount paid for the bucket (minor units, tax excluded); zero for free start, grants and plan tokens
  -- (a plan's fee is recognised over its period). value_left is the deferred revenue still held for its tokens.
  value_minor       bigint NOT NULL DEFAULT 0 CHECK (value_minor >= 0),
  value_left_minor  bigint NOT NULL DEFAULT 0 CHECK (value_left_minor >= 0 AND value_left_minor <= value_minor),
  currency          char(3) CHECK (currency IS NULL OR currency ~ '^[A-Z]{3}$'),
  holder            text CHECK (holder IS NULL OR holder IN ('patihash', 'lumetrix')),
  account           text CHECK (account IS NULL OR account IN ('bkash', 'nagad', 'stripe')),
  expires_at        timestamptz NOT NULL,
  invoice_id        uuid REFERENCES billing.invoices (id),
  grant_kind        text CHECK (grant_kind IS NULL OR grant_kind IN ('goodwill', 'compensation', 'alpha', 'pilot', 'correction')),
  reason            text CHECK (reason IS NULL OR length(reason) <= 300),
  dedupe_key        text CHECK (dedupe_key IS NULL OR length(dedupe_key) <= 120),
  state             text NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'expired', 'refunded')),
  closed_at         timestamptz,
  created_by        text NOT NULL CHECK (length(created_by) BETWEEN 1 AND 200),
  created_at        timestamptz NOT NULL,
  updated_at        timestamptz NOT NULL,
  CONSTRAINT token_buckets_left_le_granted CHECK (tokens_left <= tokens_granted),
  CONSTRAINT token_buckets_paid_has_currency CHECK (value_minor = 0 OR currency IS NOT NULL),
  CONSTRAINT token_buckets_closed_empty CHECK (state = 'open' OR (tokens_left = 0 AND value_left_minor = 0))
);
-- the free start is granted once per workspace and product; a plan once per tier and period; a pack once per invoice
CREATE UNIQUE INDEX token_buckets_free_start_uq ON billing.token_buckets (tenant_id, product) WHERE source = 'free_start';
CREATE UNIQUE INDEX token_buckets_plan_uq ON billing.token_buckets (tenant_id, tier, period_start) WHERE source = 'plan';
CREATE UNIQUE INDEX token_buckets_invoice_uq ON billing.token_buckets (tenant_id, invoice_id) WHERE invoice_id IS NOT NULL;
CREATE UNIQUE INDEX token_buckets_dedupe_uq ON billing.token_buckets (tenant_id, dedupe_key) WHERE dedupe_key IS NOT NULL;
CREATE INDEX token_buckets_spend_idx ON billing.token_buckets (tenant_id, expires_at, created_at) WHERE state = 'open';
CREATE INDEX token_buckets_expiry_idx ON billing.token_buckets (expires_at) WHERE state = 'open';
SELECT platform.enable_tenant_rls('billing.token_buckets');

CREATE TABLE billing.token_ledger (
  id           uuid PRIMARY KEY,
  tenant_id    uuid NOT NULL,
  at           timestamptz NOT NULL,
  -- grant (+, bucket) · consume (−, bucket) · reserve (−, no bucket: a hold) · settle (−, bucket: a reservation's use)
  -- · release (+, no bucket: a hold freed) · expire (−, bucket) · adjust (±, bucket) · refund (−, bucket)
  -- · debt (−, no bucket: the shortfall of a started action) · would_refuse (no bucket: shadow mode's refusal)
  kind         text NOT NULL CHECK (kind IN ('grant', 'consume', 'reserve', 'settle', 'release', 'expire', 'adjust', 'refund', 'debt', 'would_refuse')),
  action       text NOT NULL DEFAULT '' CHECK (action = '' OR action ~ '^[a-z][a-z0-9_]{1,40}$'),
  action_id    text NOT NULL DEFAULT '' CHECK (length(action_id) <= 200),
  bucket_id    uuid REFERENCES billing.token_buckets (id),
  tokens       bigint NOT NULL,
  -- value (minor units, net of tax): the deferred revenue booked (grant of a paid bucket), recognised (consume / settle:
  -- usage revenue; expire: breakage) or reversed (refund: negative); 0 for zero-value buckets
  value_minor  bigint NOT NULL DEFAULT 0,
  currency     char(3) CHECK (currency IS NULL OR currency ~ '^[A-Z]{3}$'),
  source       text CHECK (source IS NULL OR source IN ('free_start', 'grant', 'plan', 'pack')),
  mode         text CHECK (mode IS NULL OR mode IN ('shadow', 'enforce')),
  actor        text NOT NULL CHECK (length(actor) BETWEEN 1 AND 200),
  reason       text CHECK (reason IS NULL OR length(reason) <= 300),
  CONSTRAINT token_ledger_bucket_kinds CHECK ((bucket_id IS NULL) = (kind IN ('reserve', 'release', 'debt', 'would_refuse')))
);
-- idempotency: one row per (tenant, kind, action, action id, bucket)
CREATE UNIQUE INDEX token_ledger_idem_uq ON billing.token_ledger
  (tenant_id, kind, action, action_id, coalesce(bucket_id, '00000000-0000-0000-0000-000000000000'::uuid));
CREATE INDEX token_ledger_at_idx ON billing.token_ledger (tenant_id, at DESC);
CREATE INDEX token_ledger_bucket_idx ON billing.token_ledger (tenant_id, bucket_id);
CREATE INDEX token_ledger_report_idx ON billing.token_ledger (at) WHERE value_minor <> 0;
SELECT platform.enable_tenant_rls('billing.token_ledger');

-- The one exception (as books migration 0042): the deliberate whole-workspace purge (devprune.DeleteWorkspace: alpha
-- graduation, prune-e2e) deletes a workspace's rows when its transaction set owletly.purge_tenant to exactly that
-- workspace AND it runs as the role that owns this table (the migration owner). The runtime role owns nothing, so the
-- setting changes nothing from the application pool. UPDATE stays refused for everyone.
CREATE OR REPLACE FUNCTION billing.token_ledger_purge(p_tenant uuid) RETURNS boolean
LANGUAGE sql STABLE AS $$
  SELECT p_tenant IS NOT NULL
     AND coalesce(current_setting('owletly.purge_tenant', true), '') = p_tenant::text
     AND EXISTS (SELECT 1 FROM pg_class c WHERE c.oid = 'billing.token_ledger'::regclass
                   AND pg_has_role(current_user, c.relowner, 'USAGE'))
$$;

CREATE OR REPLACE FUNCTION billing.token_ledger_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' AND billing.token_ledger_purge(OLD.tenant_id) THEN
    RETURN OLD;
  END IF;
  RAISE EXCEPTION USING ERRCODE = 'BT001', MESSAGE = 'billing.token_ledger is append-only; record a correcting entry instead';
END
$$;
CREATE TRIGGER token_ledger_no_update BEFORE UPDATE OR DELETE ON billing.token_ledger
  FOR EACH ROW EXECUTE FUNCTION billing.token_ledger_immutable();

CREATE TABLE billing.token_reservations (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL,
  action      text NOT NULL CHECK (action ~ '^[a-z][a-z0-9_]{1,40}$'),
  action_id   text NOT NULL CHECK (length(action_id) BETWEEN 1 AND 200),
  units       bigint NOT NULL CHECK (units > 0),
  tokens      bigint NOT NULL CHECK (tokens >= 0),
  mode        text NOT NULL CHECK (mode IN ('shadow', 'enforce')),
  state       text NOT NULL CHECK (state IN ('held', 'settled', 'released', 'expired')),
  expires_at  timestamptz NOT NULL,
  settled_tokens bigint CHECK (settled_tokens IS NULL OR settled_tokens >= 0),
  created_at  timestamptz NOT NULL,
  updated_at  timestamptz NOT NULL,
  CONSTRAINT token_reservations_one_per_action UNIQUE (tenant_id, action, action_id)
);
CREATE INDEX token_reservations_held_idx ON billing.token_reservations (expires_at) WHERE state = 'held';
SELECT platform.enable_tenant_rls('billing.token_reservations');

CREATE TABLE billing.token_grant_requests (
  id            uuid PRIMARY KEY,
  tenant_id     uuid NOT NULL,
  tokens        bigint NOT NULL CHECK (tokens > 0),
  kind          text NOT NULL CHECK (kind IN ('goodwill', 'compensation', 'alpha', 'pilot', 'correction')),
  reason        text NOT NULL CHECK (length(reason) BETWEEN 3 AND 300),
  expires_at    timestamptz,
  status        text NOT NULL CHECK (status IN ('pending', 'approved', 'rejected')),
  requested_by  text NOT NULL CHECK (length(requested_by) BETWEEN 1 AND 200),
  requested_at  timestamptz NOT NULL,
  decided_by    text CHECK (decided_by IS NULL OR length(decided_by) BETWEEN 1 AND 200),
  decided_at    timestamptz,
  note          text CHECK (note IS NULL OR length(note) <= 500),
  bucket_id     uuid REFERENCES billing.token_buckets (id),
  CONSTRAINT token_grant_requests_decided CHECK ((status = 'pending') = (decided_at IS NULL))
);
CREATE INDEX token_grant_requests_pending_idx ON billing.token_grant_requests (requested_at) WHERE status = 'pending';
SELECT platform.enable_tenant_rls('billing.token_grant_requests');

ALTER TABLE billing.invoices DROP CONSTRAINT invoices_kind_check;
ALTER TABLE billing.invoices ADD CONSTRAINT invoices_kind_check CHECK (kind IN ('subscribe', 'renewal', 'provider', 'upgrade', 'tokens'));
