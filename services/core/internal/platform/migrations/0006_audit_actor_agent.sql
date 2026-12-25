-- Audit actor type "agent" (public beta, track C2; ADR-0030): the owner-controlled autopilot acts as a workspace's
-- agent principal (an identity.api_keys row with no secret, holding exactly the permissions of its enabled actions)
-- through the same REST routes as a person, and every audit row it causes says so. The request id of those rows is
-- "pilot:<proposal id>" (reserved for the autopilot's own calls: httpx.RequestIDMiddleware), so the proposal behind a
-- change is one filter away.
--
-- The table stays append-only: replacing a CHECK constraint updates no row (the triggers refuse UPDATE and DELETE).
-- Locks: audit_log takes every module's audited writes, so nothing here scans it under a lock that blocks them. The
-- new CHECK is added NOT VALID (an instant catalogue change, enforced at once for every new row; the old CHECK, a
-- strict subset, already held for every existing row) and validated in 0007, its own transaction, under SHARE UPDATE
-- EXCLUSIVE, which lets writes go on. The index below blocks writes while it builds (seconds at beta size); on a large
-- table an operator builds it first with
--   CREATE INDEX CONCURRENTLY IF NOT EXISTS audit_actor_type_at_idx ON platform.audit_log (actor_type, at DESC, id DESC) WHERE actor_type <> 'user';
-- and this file then skips it (data-model.md, platform.audit_log).
ALTER TABLE platform.audit_log DROP CONSTRAINT audit_log_actor_type_check;
ALTER TABLE platform.audit_log ADD CONSTRAINT audit_log_actor_type_check
  CHECK (actor_type IN ('user', 'api_key', 'agent', 'system', 'platform_admin')) NOT VALID;

-- the ops audit page's actor-type filter (one tenant or every tenant), newest first
CREATE INDEX IF NOT EXISTS audit_actor_type_at_idx ON platform.audit_log (actor_type, at DESC, id DESC) WHERE actor_type <> 'user';
