-- owletly pilot: module schema (owlKEEPER autopilot, public beta track C; ADR-0030). Owned by the pilot team.
-- Forward-only: add 0002_*.sql, ... Tenant tables: tenant_id uuid NOT NULL right after id, then
--   SELECT platform.enable_tenant_rls('pilot.<table>');
-- The action catalogue is code (catalogue.go) and the agent principal is identity's (identity.api_keys, agent =
-- 'pilot'), so the schema starts empty; the owner policies, proposals and approvals of tasks C3 to C5 live here.
-- pilot never writes another module's schema: every change it makes goes through that module's REST route.
CREATE SCHEMA IF NOT EXISTS pilot;
