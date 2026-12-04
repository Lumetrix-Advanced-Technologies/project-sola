-- owletly play: module schema. Owned by the play team. Forward-only: add 0002_*.sql, ...
-- Tenant tables: tenant_id uuid NOT NULL right after id, then
--   SELECT platform.enable_tenant_rls('play.<table>');
CREATE SCHEMA IF NOT EXISTS play;
