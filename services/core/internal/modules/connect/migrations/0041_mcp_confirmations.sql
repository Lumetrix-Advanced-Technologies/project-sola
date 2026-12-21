-- connect 0041 (open platform, 2026-12-07): AI-assistant orders above an amount wait for a person (founders' NEW-18
-- "ask for confirmation in the console above a set order amount", D-1080, alpha-plan P2p; open-platform.md §4.5).
-- Numbered far from connect's own sequence on purpose: the open-platform files are another engineer's, built in
-- parallel (forward-only, gaps allowed).
--
-- create_manual_order through /mcp keeps an order whose total is above open_platform.mcp_confirm_above (per
-- currency) as a DRAFT and records it here; a signed-in person approves (the draft is confirmed in their name) or
-- rejects it (cancelled) in the console. Unanswered ones expire after open_platform.mcp_confirm_hours (cancelled).
CREATE TABLE connect.mcp_confirmations (
  id              uuid PRIMARY KEY,
  tenant_id       uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  api_key_id      uuid NOT NULL,           -- the assistant's key or OAuth grant (identity.api_keys; no FK across modules)
  key_name        text NOT NULL CHECK (length(key_name) <= 200),
  tool            text NOT NULL CHECK (tool IN ('create_manual_order')),
  order_id        uuid NOT NULL,           -- sales.orders (draft)
  order_number    text NOT NULL DEFAULT '',
  total_minor     bigint NOT NULL CHECK (total_minor >= 0),
  currency        char(3) NOT NULL,
  threshold_minor bigint NOT NULL CHECK (threshold_minor >= 0),
  idempotency_key text NOT NULL DEFAULT '',
  status          text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected', 'expired', 'failed')),
  created_at      timestamptz NOT NULL,
  expires_at      timestamptz NOT NULL,
  decided_at      timestamptz,
  decided_by      text NOT NULL DEFAULT '' CHECK (length(decided_by) <= 200),
  reason          text NOT NULL DEFAULT '' CHECK (length(reason) <= 500),
  error           text NOT NULL DEFAULT '' CHECK (length(error) <= 500),
  CONSTRAINT mcp_confirmations_order_uq UNIQUE (tenant_id, order_id)
);
CREATE INDEX mcp_confirmations_pending_idx ON connect.mcp_confirmations (tenant_id, created_at DESC) WHERE status = 'pending';
CREATE INDEX mcp_confirmations_expiry_idx ON connect.mcp_confirmations (expires_at) WHERE status = 'pending';
SELECT platform.enable_tenant_rls('connect.mcp_confirmations');

-- pending confirmations past their deadline (ids only; the work runs in tenant transactions under RLS)
CREATE FUNCTION connect.due_mcp_confirmations(p_now timestamptz, p_limit int)
RETURNS TABLE (tenant_id uuid, confirmation_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT c.tenant_id, c.id FROM connect.mcp_confirmations c
   WHERE c.status = 'pending' AND c.expires_at <= p_now
   ORDER BY c.expires_at
   LIMIT greatest(1, least(p_limit, 5000))
$$;
REVOKE ALL ON FUNCTION connect.due_mcp_confirmations(timestamptz, int) FROM PUBLIC;
