-- books 0041 (2026-12-07): automatic tax-rate updates with advance notice (founders' P2-11, D-1096, alpha-plan P2t;
-- before the June 2027 Finance Act). Numbered apart from books' own sequence on purpose (forward-only, gaps allowed).
--
-- The dated rate table: one row per statutory rate change an operator scheduled (books global setting
-- tax_rate_overrides.<country>.<code> with rate_bps and effective_from; before that date the previous rate applies).
-- The switch job (books.tax_rate_switch) tells the owners of every workspace of that country
-- tax_rate_change_notice_days before the date, and on the date moves their books tax codes and their products from
-- the old rate to the new one. Platform data (a country's statute), not a workspace's: no tenant_id; only books reads
-- it, and the per-workspace changes run in tenant transactions under RLS.
CREATE TABLE books.tax_rate_changes (
  id                uuid PRIMARY KEY,
  country           char(2) NOT NULL,
  code              text NOT NULL CHECK (code ~ '^[A-Z][A-Z0-9_]{1,19}$'),
  effective_from    date NOT NULL,
  from_bps          int NOT NULL CHECK (from_bps BETWEEN 0 AND 10000),
  to_bps            int NOT NULL CHECK (to_bps BETWEEN 0 AND 10000),
  source            text NOT NULL DEFAULT '' CHECK (length(source) <= 500),
  created_at        timestamptz NOT NULL,
  notice_sent_at    timestamptz,
  applied_at        timestamptz,
  workspaces        int NOT NULL DEFAULT 0,
  codes_updated     int NOT NULL DEFAULT 0,
  products_updated  int NOT NULL DEFAULT 0,
  -- products keep a numeric rate: they move only when the old rate meant this code alone in the regime
  products_skipped  text NOT NULL DEFAULT '' CHECK (length(products_skipped) <= 300),
  cancelled_at      timestamptz, -- the operator withdrew the change before it applied
  CONSTRAINT tax_rate_changes_uq UNIQUE (country, code, effective_from)
);

ALTER TABLE books.tax_rate_changes ENABLE ROW LEVEL SECURITY;
ALTER TABLE books.tax_rate_changes FORCE ROW LEVEL SECURITY;
CREATE POLICY platform_only ON books.tax_rate_changes
  USING (current_setting('app.bypass_rls', true) = 'on')
  WITH CHECK (current_setting('app.bypass_rls', true) = 'on');
