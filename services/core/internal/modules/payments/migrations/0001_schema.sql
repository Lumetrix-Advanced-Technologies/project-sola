-- owletly payments (online payments, ADR-0021 Flow B): module schema. Owned by the payments team.
-- Forward-only: add 0002_*.sql, ...
-- Tenant tables: tenant_id uuid NOT NULL right after id, then
--   SELECT platform.enable_tenant_rls('payments.<table>');
CREATE SCHEMA IF NOT EXISTS payments;
