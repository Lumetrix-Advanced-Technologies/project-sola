-- owletly payments 0008 (2026-12-18, BUG-0481): an operator's per-workspace override of the country pack's payment
-- providers (ADR-0021 §3 "ops can override per tenant"; the founders' default of 2026-12-18). An override only ever
-- NARROWS what the workspace's country pack offers (the service refuses any provider the pack does not offer now, and
-- countrypack.Pack.WithProviderOverride ignores one anyway): never Stripe or cards for a Bangladeshi workspace outside
-- the counsel-gated card contingency (D-585 / D-586), never bKash elsewhere, never Nagad for shoppers (D-1120). One row
-- per workspace, none by default; clearing the override deletes the row (the audit log keeps the history:
-- payments.provider_override.set / .cleared, with the reason). Set and cleared through the ops actions
-- payments.set_provider_override / payments.clear_provider_override only (no merchant route writes it).
CREATE TABLE payments.provider_overrides (
  id         uuid PRIMARY KEY,
  tenant_id  uuid NOT NULL UNIQUE REFERENCES platform.tenants(id),
  -- the providers the workspace keeps (an empty array: no online provider, cash on delivery only)
  providers  text[] NOT NULL CHECK (cardinality(providers) <= 8 AND array_position(providers, NULL) IS NULL),
  reason     text NOT NULL CHECK (length(btrim(reason)) BETWEEN 3 AND 500),
  set_by     text NOT NULL CHECK (length(set_by) BETWEEN 1 AND 200),
  -- created_at: the override first set since the workspace's last clear; updated_at: its last change (the "set at" ops
  -- and the console show). Written from the service clock like payments' other tables (no default, no touch trigger;
  -- data-model §3.1)
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  -- optimistic lock (C11): a change or a clear applies only to the version it read, so its audit row's "before" is
  -- exactly the override it replaced when two operators change one workspace at once
  version    int NOT NULL DEFAULT 1
);
SELECT platform.enable_tenant_rls('payments.provider_overrides');
