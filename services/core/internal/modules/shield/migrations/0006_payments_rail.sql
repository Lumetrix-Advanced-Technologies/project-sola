-- owletly shield: the advance fee moves onto the payments integration (ADR-0021 step 4, 2026-12-02).
--
-- New advance attempts are collected through contracts.Payments (rail 'payments'): the shopper pays the merchant's
-- own bKash merchant account (Nagad only where operations switched it on), payments verifies the result and
-- shield follows its events. Attempts created before this migration keep the deprecated wallet kind (rail
-- 'wallet') until they finish; the ops action shield.migrate_advance_payments reports and moves stragglers.
-- Applied migrations are never edited.

-- Every existing row is a wallet-kind attempt; rows inserted from now on default to the payments rail.
ALTER TABLE shield.advance_payments ADD COLUMN rail text NOT NULL DEFAULT 'wallet' CHECK (rail IN ('wallet','payments'));
ALTER TABLE shield.advance_payments ALTER COLUMN rail SET DEFAULT 'payments';

-- The payments attempt that holds (or last tried to collect) this advance. A payments-rail row has no provider
-- yet until the shopper picks one ('' until then); wallet rows keep their bKash / Nagad wallet.
ALTER TABLE shield.advance_payments ADD COLUMN payment_attempt_id uuid;
ALTER TABLE shield.advance_payments DROP CONSTRAINT advance_payments_provider_check;
ALTER TABLE shield.advance_payments ADD CONSTRAINT advance_payments_provider_check CHECK (
  (rail = 'wallet' AND provider IN ('bkash','nagad')) OR (rail = 'payments' AND provider ~ '^[a-z0-9_]{0,40}$'));
CREATE UNIQUE INDEX advance_payments_attempt_uq ON shield.advance_payments (tenant_id, payment_attempt_id)
  WHERE payment_attempt_id IS NOT NULL;

-- Refund clock (Digital Commerce Operation Guidelines 2021 ৩.৫.১ / ৩.৪.৪, Bangladesh Bank PSD Circular 10/2023;
-- kb/legal/bangladesh-payments-and-bkash.md §5 A7–A11): when an advance must go back to the shopper (order
-- cancelled after paying, late or duplicate payment), the deadline and why. Cleared when the advance is refunded
-- in full or a late payment is applied to the order.
ALTER TABLE shield.advance_payments
  ADD COLUMN refund_due_at     timestamptz,
  ADD COLUMN refund_due_reason text;
CREATE INDEX advance_payments_refund_due_idx ON shield.advance_payments (tenant_id, refund_due_at) WHERE refund_due_at IS NOT NULL;

-- Every payments attempt created for an advance attempt (seq 1, 2, … per advance: a closed attempt is followed by
-- a new one when the shopper tries again, or switches provider). A capture reported for any of them is found and
-- applied — never dropped (the wallet_payments rule of review R4, for the payments rail).
CREATE TABLE shield.advance_payment_attempts (
  id                 uuid PRIMARY KEY,
  tenant_id          uuid NOT NULL REFERENCES platform.tenants(id),
  advance_id         uuid NOT NULL REFERENCES shield.advance_payments(id),
  order_id           uuid NOT NULL,
  payment_attempt_id uuid NOT NULL,
  seq                int NOT NULL CHECK (seq >= 1),
  provider           text NOT NULL,
  created_at         timestamptz NOT NULL,
  UNIQUE (tenant_id, payment_attempt_id),
  UNIQUE (tenant_id, advance_id, seq)
);
CREATE INDEX advance_payment_attempts_advance_idx ON shield.advance_payment_attempts (tenant_id, advance_id);
SELECT platform.enable_tenant_rls('shield.advance_payment_attempts');
COMMENT ON TABLE shield.advance_payment_attempts IS 'Every contracts.Payments attempt created for an advance attempt (rail payments).';

-- Counts only (no PII, no amounts): which workspaces still hold deprecated wallet-kind advances. Ops health and the
-- one-off action shield.migrate_advance_payments use it to find stragglers across tenants.
CREATE FUNCTION shield.legacy_wallet_advances()
RETURNS TABLE (tenant_id uuid, open_count bigint, paid_count bigint)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT a.tenant_id,
         count(*) FILTER (WHERE a.status = 'initiated'),
         count(*) FILTER (WHERE a.status IN ('paid','refunded')
                            AND coalesce(a.paid_amount_minor, 0) > coalesce(a.refunded_amount_minor, CASE WHEN a.status = 'refunded' THEN a.paid_amount_minor ELSE 0 END))
    FROM shield.advance_payments a
   WHERE a.rail = 'wallet'
   GROUP BY a.tenant_id
  HAVING count(*) FILTER (WHERE a.status = 'initiated') > 0
      OR count(*) FILTER (WHERE a.status IN ('paid','refunded')
                            AND coalesce(a.paid_amount_minor, 0) > coalesce(a.refunded_amount_minor, CASE WHEN a.status = 'refunded' THEN a.paid_amount_minor ELSE 0 END)) > 0
$$;
REVOKE ALL ON FUNCTION shield.legacy_wallet_advances() FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA shield).
