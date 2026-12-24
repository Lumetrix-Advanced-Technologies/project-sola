-- owletly stock: when branch pricing was last switched, as the till's catalogue feed saw it (public beta, track B7).
--
-- Switching the flag stock.branch_pricing on or off moves the price of every product with a branch price or a branch
-- promotion without a product row, a price event or a branch price changing, so the feed's delta could not see it and
-- a till kept the old prices until its daily full sync while sales re-priced every counter sale (422 price_changed).
-- The feed records the state it serves; when it differs from the recorded one, changed_at moves to now and every
-- delta since an earlier time asks for a full sync. changed_at is NULL until the state first changes (the first
-- observation of a workspace: no till was served under another state).
CREATE TABLE stock.pricing_state (
  tenant_id      uuid PRIMARY KEY REFERENCES platform.tenants(id) ON DELETE CASCADE,
  branch_pricing boolean NOT NULL,
  changed_at     timestamptz
);
SELECT platform.enable_tenant_rls('stock.pricing_state');
COMMENT ON TABLE stock.pricing_state IS 'the branch-pricing state the catalogue feed last served and when it last changed (B7)';
