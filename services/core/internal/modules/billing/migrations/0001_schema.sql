-- owletly billing (ADR-0021 Flow A: merchant pays Owletly): module schema. Owned by the billing team.
-- Forward-only: add 0002_*.sql, ...
-- Platform-level tables (plans) carry no tenant_id; tenant tables: tenant_id uuid NOT NULL right after id, then
--   SELECT platform.enable_tenant_rls('billing.<table>');
CREATE SCHEMA IF NOT EXISTS billing;
