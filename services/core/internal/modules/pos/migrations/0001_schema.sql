-- owletly pos: module schema (owlERP POS, public beta track B3). Owned by the pos team. Forward-only: add 0002_*.sql, ...
-- Tenant tables: tenant_id uuid NOT NULL right after id, then
--   SELECT platform.enable_tenant_rls('pos.<table>');
CREATE SCHEMA IF NOT EXISTS pos;
