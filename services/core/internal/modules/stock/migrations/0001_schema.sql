-- owletly stock: module schema. Owned by the stock team. Forward-only: add 0002_*.sql, ...
-- Tenant tables: tenant_id uuid NOT NULL right after id, then
--   SELECT platform.enable_tenant_rls('stock.<table>');
CREATE SCHEMA IF NOT EXISTS stock;
