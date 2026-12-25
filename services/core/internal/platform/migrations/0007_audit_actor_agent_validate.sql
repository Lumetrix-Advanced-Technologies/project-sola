-- Validates the actor-type CHECK that 0006 added NOT VALID (public beta, track C2; ADR-0030). In a transaction of its
-- own, VALIDATE CONSTRAINT holds SHARE UPDATE EXCLUSIVE on platform.audit_log while it scans: inserts (every audited
-- write) go on meanwhile. Every row already satisfies it (the CHECK it replaced allowed a subset of its values).
ALTER TABLE platform.audit_log VALIDATE CONSTRAINT audit_log_actor_type_check;
