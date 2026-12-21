-- owletly books: module schema. Owned by the books team. Forward-only: add 0002_*.sql, ...
-- Tenant tables: tenant_id uuid NOT NULL right after id, then
--   SELECT platform.enable_tenant_rls('books.<table>');
CREATE SCHEMA IF NOT EXISTS books;
